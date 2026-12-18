package rtc

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

func TestNoRelayReturnsStunOnly(t *testing.T) {
	p := NewProvider(Settings{STUNURLs: []string{"stun:a:1"}})
	r := p.ICEServers(context.Background(), "u1", now)
	if r.HasRelay || len(r.ICEServers) != 1 || r.ICEServers[0].URLs[0] != "stun:a:1" {
		t.Fatalf("unexpected %+v", r)
	}
}

func TestSharedSecretCredentials(t *testing.T) {
	p := NewProvider(Settings{STUNURLs: []string{"stun:a:1"}, TURNURLs: []string{"turn:t:3478"}, TURNSecret: "s3cret"})
	r := p.ICEServers(context.Background(), "user-1", now)
	if !r.HasRelay || len(r.ICEServers) != 2 {
		t.Fatalf("expected relay, got %+v", r)
	}
	turn := r.ICEServers[1]
	parts := strings.SplitN(turn.Username, ":", 2)
	if len(parts) != 2 || parts[1] != "user-1" {
		t.Fatalf("bad username %q", turn.Username)
	}
	mac := hmac.New(sha1.New, []byte("s3cret"))
	mac.Write([]byte(turn.Username))
	if want := base64.StdEncoding.EncodeToString(mac.Sum(nil)); turn.Credential != want {
		t.Fatalf("credential mismatch")
	}
	if want := fmt.Sprint(now.Add(credentialTTL).Unix()); parts[0] != want {
		t.Fatalf("expiry %s, want %s", parts[0], want)
	}
}

func TestStaticCredentials(t *testing.T) {
	p := NewProvider(Settings{TURNURLs: []string{"turn:t:3478"}, TURNUsername: "u", TURNCredential: "c"})
	r := p.ICEServers(context.Background(), "x", now)
	if !r.HasRelay || r.ICEServers[len(r.ICEServers)-1].Username != "u" {
		t.Fatalf("unexpected %+v", r)
	}
}

func TestCloudflareFetchCacheAndFallback(t *testing.T) {
	calls := 0
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer tok" || r.Method != http.MethodPost {
			w.WriteHeader(401)
			return
		}
		if fail {
			w.WriteHeader(500)
			return
		}
		w.Write([]byte(`{"iceServers":[{"urls":["stun:stun.cloudflare.com:3478"]},{"urls":["turn:turn.cloudflare.com:3478?transport=udp","turns:turn.cloudflare.com:443?transport=tcp"],"username":"cfu","credential":"cfc"}]}`))
	}))
	defer srv.Close()

	p := NewProvider(Settings{CloudflareKeyID: "k", CloudflareToken: "tok", TURNURLs: []string{"turn:backup:3478"}, TURNUsername: "b", TURNCredential: "b"})
	p.cfURL = srv.URL
	r := p.ICEServers(context.Background(), "x", now)
	if !r.HasRelay || r.ICEServers[len(r.ICEServers)-1].Username != "cfu" {
		t.Fatalf("expected cloudflare relay, got %+v", r)
	}
	p.ICEServers(context.Background(), "y", now.Add(time.Hour))
	if calls != 1 {
		t.Fatalf("expected cached credentials, got %d calls", calls)
	}

	// After the cache expires and Cloudflare is down, fall back to the static relay.
	fail = true
	r = p.ICEServers(context.Background(), "z", now.Add(credentialTTL+time.Minute))
	if !r.HasRelay || r.ICEServers[len(r.ICEServers)-1].Username != "b" {
		t.Fatalf("expected fallback relay, got %+v", r)
	}
}

func TestParseSingleObjectAndStringURL(t *testing.T) {
	s, err := parseServers(json.RawMessage(`{"urls":"turn:x:3478","username":"u","credential":"c"}`))
	if err != nil || len(s) != 1 || s[0].URLs[0] != "turn:x:3478" {
		t.Fatalf("got %+v %v", s, err)
	}
}
