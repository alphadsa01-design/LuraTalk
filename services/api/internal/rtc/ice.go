// Package rtc hands browsers the ICE servers they need to set up a call.
//
// Direct (peer-to-peer) audio fails on many mobile-data and office networks.
// A TURN relay fixes that, and this package supports three ways to get one,
// all optional and all configured with environment variables:
//
//   - Cloudflare Realtime TURN: CLOUDFLARE_TURN_KEY_ID + CLOUDFLARE_TURN_API_TOKEN
//   - Self-hosted coturn with use-auth-secret: TURN_URLS + TURN_SECRET
//   - Any TURN service with fixed login: TURN_URLS + TURN_USERNAME + TURN_CREDENTIAL
//
// With none of them set, only public STUN servers are returned and calls work
// wherever a direct connection is possible.
package rtc

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// ICEServer mirrors the browser's RTCIceServer.
type ICEServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// Response is what GET /rtc/ice-servers returns.
type Response struct {
	ICEServers []ICEServer `json:"iceServers"`
	TTL        int         `json:"ttl"`      // seconds the credentials stay valid
	HasRelay   bool        `json:"hasRelay"` // false means no TURN is configured
}

// Settings are read once from the environment.
type Settings struct {
	STUNURLs        []string
	TURNURLs        []string
	TURNSecret      string
	TURNUsername    string
	TURNCredential  string
	CloudflareKeyID string
	CloudflareToken string
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// FromEnv reads the relay settings. stunURL is the configured STUN server.
func FromEnv(stunURL string) Settings {
	stun := splitList(stunURL)
	if len(stun) == 0 {
		stun = []string{"stun:stun.l.google.com:19302"}
	}
	stun = append(stun, "stun:stun.cloudflare.com:3478")
	return Settings{
		STUNURLs:        stun,
		TURNURLs:        splitList(os.Getenv("TURN_URLS")),
		TURNSecret:      os.Getenv("TURN_SECRET"),
		TURNUsername:    os.Getenv("TURN_USERNAME"),
		TURNCredential:  os.Getenv("TURN_CREDENTIAL"),
		CloudflareKeyID: os.Getenv("CLOUDFLARE_TURN_KEY_ID"),
		CloudflareToken: os.Getenv("CLOUDFLARE_TURN_API_TOKEN"),
	}
}

const credentialTTL = 6 * time.Hour

// Provider builds ICE server lists, caching Cloudflare credentials.
type Provider struct {
	settings Settings
	client   *http.Client
	cfURL    string

	mu       sync.Mutex
	cfCache  []ICEServer
	cfExpiry time.Time
}

func NewProvider(s Settings) *Provider {
	p := &Provider{settings: s, client: &http.Client{Timeout: 4 * time.Second}}
	if s.CloudflareKeyID != "" {
		p.cfURL = fmt.Sprintf("https://rtc.live.cloudflare.com/v1/turn/keys/%s/credentials/generate-ice-servers", s.CloudflareKeyID)
	}
	switch {
	case s.CloudflareKeyID != "" && s.CloudflareToken != "":
		log.Println("[RTC] TURN relay: Cloudflare")
	case len(s.TURNURLs) > 0 && s.TURNSecret != "":
		log.Println("[RTC] TURN relay: shared-secret (coturn)")
	case len(s.TURNURLs) > 0 && s.TURNUsername != "":
		log.Println("[RTC] TURN relay: static credentials")
	default:
		log.Println("[RTC] No TURN relay configured: calls on strict networks (mobile data, office Wi-Fi) may fail to connect")
	}
	return p
}

// sharedSecretCredential implements the TURN REST API used by coturn's
// use-auth-secret: username "<expiry>:<user>", password HMAC-SHA1(secret, username).
func sharedSecretCredential(secret, userID string, expires time.Time) (string, string) {
	username := fmt.Sprintf("%d:%s", expires.Unix(), userID)
	mac := hmac.New(sha1.New, []byte(secret))
	mac.Write([]byte(username))
	return username, base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// ICEServers returns the servers for one user.
func (p *Provider) ICEServers(ctx context.Context, userID string, now time.Time) Response {
	s := p.settings
	resp := Response{ICEServers: []ICEServer{{URLs: s.STUNURLs}}, TTL: int(credentialTTL.Seconds())}

	if s.CloudflareKeyID != "" && s.CloudflareToken != "" {
		if servers, err := p.cloudflare(ctx, now); err == nil && len(servers) > 0 {
			resp.ICEServers = append(resp.ICEServers, servers...)
			resp.HasRelay = true
			return resp
		} else if err != nil {
			log.Printf("[RTC] Cloudflare TURN credentials failed: %v", err)
		}
	}

	if len(s.TURNURLs) > 0 {
		switch {
		case s.TURNSecret != "":
			u, c := sharedSecretCredential(s.TURNSecret, userID, now.Add(credentialTTL))
			resp.ICEServers = append(resp.ICEServers, ICEServer{URLs: s.TURNURLs, Username: u, Credential: c})
			resp.HasRelay = true
		case s.TURNUsername != "" && s.TURNCredential != "":
			resp.ICEServers = append(resp.ICEServers, ICEServer{URLs: s.TURNURLs, Username: s.TURNUsername, Credential: s.TURNCredential})
			resp.HasRelay = true
		}
	}
	return resp
}

// cloudflare fetches short-lived credentials, reusing them while more than
// half of their lifetime is left.
func (p *Provider) cloudflare(ctx context.Context, now time.Time) ([]ICEServer, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cfCache != nil && now.Before(p.cfExpiry) {
		return p.cfCache, nil
	}

	body, _ := json.Marshal(map[string]int{"ttl": int((2 * credentialTTL).Seconds())})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.settings.CloudflareToken)
	req.Header.Set("Content-Type", "application/json")
	res, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return nil, fmt.Errorf("status %d", res.StatusCode)
	}

	// The API returns {"iceServers": [...]} (or a single object on older keys).
	var raw struct {
		ICEServers json.RawMessage `json:"iceServers"`
	}
	if err := json.NewDecoder(res.Body).Decode(&raw); err != nil {
		return nil, err
	}
	servers, err := parseServers(raw.ICEServers)
	if err != nil {
		return nil, err
	}
	p.cfCache = servers
	p.cfExpiry = now.Add(credentialTTL)
	return servers, nil
}

// parseServers accepts an array or a single server, with "urls" as a string or list.
func parseServers(data json.RawMessage) ([]ICEServer, error) {
	type rawServer struct {
		URLs       json.RawMessage `json:"urls"`
		Username   string          `json:"username"`
		Credential string          `json:"credential"`
	}
	var list []rawServer
	if err := json.Unmarshal(data, &list); err != nil {
		var one rawServer
		if err2 := json.Unmarshal(data, &one); err2 != nil {
			return nil, err
		}
		list = []rawServer{one}
	}
	var out []ICEServer
	for _, r := range list {
		var urls []string
		if err := json.Unmarshal(r.URLs, &urls); err != nil {
			var single string
			if json.Unmarshal(r.URLs, &single) == nil && single != "" {
				urls = []string{single}
			}
		}
		if len(urls) == 0 {
			continue
		}
		out = append(out, ICEServer{URLs: urls, Username: r.Username, Credential: r.Credential})
	}
	return out, nil
}
