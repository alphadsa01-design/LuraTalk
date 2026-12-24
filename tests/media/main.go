package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/livekit/protocol/livekit"
	lklog "github.com/livekit/protocol/logger"
	lksdk "github.com/livekit/server-sdk-go/v2"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

type envelope struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}
type match struct {
	Room      string `json:"roomName"`
	URL       string `json:"livekitUrl"`
	Token     string `json:"livekitToken"`
	Initiator bool   `json:"isInitiator"`
}
type participant struct {
	ws                        *websocket.Conn
	match                     match
	room                      *lksdk.Room
	audio, screen             *lksdk.LocalTrack
	audioPackets, videoFrames atomic.Int64
	disconnected              atomic.Bool
}

var client = &http.Client{Timeout: 35 * time.Second,
	Transport: &http.Transport{MaxIdleConns: 100, MaxIdleConnsPerHost: 100}}

func joinApp(base string, p *participant) error {
	res, err := client.Post(base+"/api/v1/auth/anonymous", "application/json", bytes.NewBufferString(`{}`))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("anonymous auth: %d", res.StatusCode)
	}
	var auth struct{ Token string }
	if err := json.NewDecoder(res.Body).Decode(&auth); err != nil {
		return err
	}
	dialer := websocket.Dialer{HandshakeTimeout: 20 * time.Second, Subprotocols: []string{"aura-auth", auth.Token}}
	p.ws, _, err = dialer.Dial("ws"+strings.TrimPrefix(base, "http")+"/ws", http.Header{"Origin": {base}})
	if err != nil {
		return err
	}
	if p.ws.Subprotocol() != "aura-auth" {
		return fmt.Errorf("unexpected negotiated subprotocol")
	}
	p.ws.SetReadDeadline(time.Now().Add(30 * time.Second))
	var event envelope
	if err := p.ws.ReadJSON(&event); err != nil {
		return err
	}
	if event.Type != "system:connected" {
		return fmt.Errorf("unexpected first event %s", event.Type)
	}
	return nil
}
func awaitMatch(p *participant) error {
	p.ws.SetReadDeadline(time.Now().Add(45 * time.Second))
	if err := p.ws.WriteJSON(envelope{Type: "queue:join", Payload: json.RawMessage(`{"mode":"voice","preferences":{"nativeLanguage":"en"}}`)}); err != nil {
		return err
	}
	for {
		var event envelope
		if err := p.ws.ReadJSON(&event); err != nil {
			return err
		}
		if event.Type == "match:found" {
			if err := json.Unmarshal(event.Payload, &p.match); err != nil {
				return err
			}
			if p.match.Token == "" || p.match.URL == "" {
				return fmt.Errorf("missing LiveKit access")
			}
			p.ws.SetReadDeadline(time.Time{})
			go func() {
				for {
					if _, _, err := p.ws.ReadMessage(); err != nil {
						return
					}
				}
			}()
			return nil
		}
	}
}
func joinMedia(p *participant) error {
	cb := lksdk.NewRoomCallback()
	cb.OnDisconnected = func() { p.disconnected.Store(true) }
	cb.OnTrackSubscribed = func(track *webrtc.TrackRemote, publication *lksdk.RemoteTrackPublication, _ *lksdk.RemoteParticipant) {
		go func() {
			for {
				packet, _, err := track.ReadRTP()
				if err != nil {
					return
				}
				switch publication.Source() {
				case livekit.TrackSource_MICROPHONE:
					p.audioPackets.Add(1)
				case livekit.TrackSource_SCREEN_SHARE:
					if packet.Marker {
						p.videoFrames.Add(1)
					}
				}
			}
		}()
	}
	audio, err := lksdk.NewLocalTrack(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2})
	if err != nil {
		return err
	}
	p.audio = audio
	opts := []lksdk.ConnectOption{lksdk.WithConnectTimeout(40 * time.Second), lksdk.WithSinglePeerConnection(), lksdk.WithTrack(audio, &lksdk.TrackPublicationOptions{Name: "microphone", Source: livekit.TrackSource_MICROPHONE})}
	if p.match.Initiator {
		screen, err := lksdk.NewLocalTrack(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000})
		if err != nil {
			return err
		}
		p.screen = screen
		opts = append(opts, lksdk.WithTrack(screen, &lksdk.TrackPublicationOptions{Name: "display", Source: livekit.TrackSource_SCREEN_SHARE, VideoWidth: 640, VideoHeight: 360}))
	}
	p.room, err = lksdk.ConnectToRoomWithToken(p.match.URL, p.match.Token, cb, opts...)
	return err
}
func parallel(ps []*participant, limit int, action func(*participant) error) error {
	var wg sync.WaitGroup
	var next atomic.Int64
	var completed atomic.Int64
	var failures atomic.Int64
	var first sync.Once
	var firstErr error
	for range min(limit, len(ps)) {
		wg.Go(func() {
			for {
				i := int(next.Add(1)) - 1
				if i >= len(ps) {
					return
				}
				if err := action(ps[i]); err != nil {
					failures.Add(1)
					first.Do(func() { firstErr = fmt.Errorf("participant %d: %w", i, err) })
				}
				if n := completed.Add(1); n%250 == 0 {
					log.Printf("progress: %d/%d", n, len(ps))
				}
			}
		})
	}
	wg.Wait()
	if firstErr != nil {
		return fmt.Errorf("%d/%d failed; first: %w", failures.Load(), len(ps), firstErr)
	}
	return nil
}
func send(ctx context.Context, i int, p *participant, frames [][]byte, writes *atomic.Int64) {
	// Opus DTX silence is a protocol fixture. Browser testing separately asserts
	// decoded nonzero microphone energy through the same stack.
	offset := time.NewTimer(time.Duration(i%20) * time.Millisecond)
	select {
	case <-ctx.Done():
		offset.Stop()
		return
	case <-offset.C:
	}
	audio := time.NewTicker(20 * time.Millisecond)
	defer audio.Stop()
	var video <-chan time.Time
	if p.screen != nil {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		video = ticker.C
	}
	n := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-audio.C:
			if err := p.audio.WriteSample(media.Sample{Data: []byte{0xf8, 0xff, 0xfe}, Duration: 20 * time.Millisecond}, nil); err != nil {
				writes.Add(1)
			}
		case <-video:
			if err := p.screen.WriteSample(media.Sample{Data: frames[n%len(frames)], Duration: 100 * time.Millisecond}, nil); err != nil {
				writes.Add(1)
			}
			n++
		}
	}
}
func readIVF(path string) ([][]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	header := make([]byte, 32)
	if _, err = io.ReadFull(f, header); err != nil || string(header[:4]) != "DKIF" {
		return nil, fmt.Errorf("invalid IVF file")
	}
	var frames [][]byte
	head := make([]byte, 12)
	for {
		_, err := io.ReadFull(f, head)
		if err == io.EOF {
			return frames, nil
		}
		if err != nil {
			return nil, err
		}
		length := binary.LittleEndian.Uint32(head)
		if length > 1<<20 {
			return nil, fmt.Errorf("oversize frame")
		}
		frame := make([]byte, length)
		if _, err = io.ReadFull(f, frame); err != nil {
			return nil, err
		}
		frames = append(frames, frame)
	}
}
func run() error {
	base := flag.String("base", "http://localhost:3030", "AirTalk proxy origin")
	count := flag.Int("count", 1500, "participants, must be even")
	limit := flag.Int("ramp", 48, "concurrent connection workers")
	duration := flag.Duration("hold", 20*time.Second, "media check interval after all clients join")
	fixture := flag.String("fixture", "screen.ivf", "640x360, 10fps VP8 screen fixture")
	flag.Parse()
	if *count < 2 || *count%2 != 0 || *limit < 1 || *duration < 5*time.Second {
		return fmt.Errorf("invalid workload")
	}
	lksdk.SetLogger(lklog.GetDiscardLogger())
	frames, err := readIVF(*fixture)
	if err != nil || len(frames) == 0 {
		return fmt.Errorf("screen fixture: %v", err)
	}
	start := time.Now()
	ps := make([]*participant, *count)
	for i := range ps {
		ps[i] = new(participant)
	}
	defer func() {
		_ = parallel(ps, 64, func(p *participant) error {
			if p.room != nil {
				p.room.Disconnect()
			}
			if p.ws != nil {
				p.ws.Close()
			}
			return nil
		})
	}()
	log.Printf("opening %d AirTalk connections", *count)
	if err = parallel(ps, *limit, func(p *participant) error { return joinApp(*base, p) }); err != nil {
		return err
	}
	log.Printf("queueing %d voice participants after %v", *count, time.Since(start))
	if err = parallel(ps, *count, awaitMatch); err != nil {
		return err
	}
	rooms := map[string]int{}
	var publishers int
	for _, p := range ps {
		rooms[p.match.Room]++
		if p.match.Initiator {
			publishers++
		}
	}
	if len(rooms) != *count/2 || publishers != *count/2 {
		return fmt.Errorf("bad workload pairing: rooms=%d publishers=%d", len(rooms), publishers)
	}
	for _, size := range rooms {
		if size != 2 {
			return fmt.Errorf("bad room size %d", size)
		}
	}
	mediaStart := time.Now()
	log.Printf("negotiating WebRTC audio and %d screen tracks", publishers)
	if err = parallel(ps, *limit, joinMedia); err != nil {
		return err
	}
	log.Printf("all %d joined LiveKit in %v, sending frames", *count, time.Since(mediaStart))
	var writes atomic.Int64
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var senders sync.WaitGroup
	for i, p := range ps {
		senders.Go(func() { send(ctx, i, p, frames, &writes) })
	}
	time.Sleep(*duration)
	cancel()
	senders.Wait()
	audio, video := make([]int64, 0, len(ps)), make([]int64, 0, publishers)
	var dropped, missingAudio, missingVideo int
	for _, p := range ps {
		if p.disconnected.Load() {
			dropped++
		}
		a := p.audioPackets.Load()
		audio = append(audio, a)
		if a < int64((*duration/(20*time.Millisecond))*8/10) {
			missingAudio++
		}
		if !p.match.Initiator {
			v := p.videoFrames.Load()
			video = append(video, v)
			if v < int64((*duration/(100*time.Millisecond))*7/10) {
				missingVideo++
			}
		}
	}
	sort.Slice(audio, func(i, j int) bool { return audio[i] < audio[j] })
	sort.Slice(video, func(i, j int) bool { return video[i] < video[j] })
	log.Printf("RESULT participants=%d rooms=%d screenPublishers=%d hold=%s audioOK=%d/%d videoOK=%d/%d disconnects=%d writeErrors=%d audioPacketsMin/Median=%d/%d videoFramesMin/Median=%d/%d",
		len(ps), len(rooms), publishers, *duration, len(ps)-missingAudio, len(ps), publishers-missingVideo, publishers, dropped, writes.Load(), audio[0], audio[len(audio)/2], video[0], video[len(video)/2])
	if missingAudio+missingVideo+dropped > 0 || writes.Load() > 0 {
		return fmt.Errorf("media acceptance criteria failed")
	}
	return nil
}
func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
