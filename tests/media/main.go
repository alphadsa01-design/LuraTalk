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
	"path/filepath"
	"sort"
	"strconv"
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
	audioSent, videoSent      atomic.Int64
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
func joinMedia(p *participant, mediaURL string, directICE bool, retries *atomic.Int64) error {
	if mediaURL == "" {
		mediaURL = p.match.URL
	}
	opts := []lksdk.ConnectOption{
		lksdk.WithConnectTimeout(10 * time.Second),
		lksdk.WithSinglePeerConnection(),
	}
	if directICE {
		opts = append(opts, lksdk.WithDisableTURN())
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			retries.Add(1)
			time.Sleep(time.Duration(attempt) * 150 * time.Millisecond)
		}
		callback := lksdk.NewRoomCallback()
		var connected atomic.Bool
		callback.OnDisconnected = func() {
			if connected.Load() {
				p.disconnected.Store(true)
			}
		}
		callback.OnTrackSubscribed = func(track *webrtc.TrackRemote, publication *lksdk.RemoteTrackPublication, _ *lksdk.RemoteParticipant) {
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
		room := lksdk.NewRoom(callback)
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		lastErr = room.JoinWithContextAndToken(ctx, mediaURL, p.match.Token, opts...)
		cancel()
		if lastErr == nil {
			connected.Store(true)
			p.room = room
			return nil
		}
		room.Disconnect()
	}
	return lastErr
}

func publishMedia(p *participant) error {
	audio, err := lksdk.NewLocalTrack(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2})
	if err != nil {
		return err
	}
	if _, err = p.room.LocalParticipant.PublishTrack(audio, &lksdk.TrackPublicationOptions{
		Name: "microphone", Source: livekit.TrackSource_MICROPHONE,
	}); err != nil {
		return err
	}
	p.audio = audio
	if !p.match.Initiator {
		return nil
	}
	screen, err := lksdk.NewLocalTrack(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000})
	if err != nil {
		return err
	}
	if _, err = p.room.LocalParticipant.PublishTrack(screen, &lksdk.TrackPublicationOptions{
		Name: "display", Source: livekit.TrackSource_SCREEN_SHARE, VideoWidth: 640, VideoHeight: 360,
	}); err != nil {
		return err
	}
	p.screen = screen
	return nil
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
				if n := completed.Add(1); n%100 == 0 {
					log.Printf("progress: %d/%d completed (%d failed)", n, len(ps), failures.Load())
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
	// Use Opus DTX silence to test transport without recording personal audio.
	// The browser test separately checks that decoded microphone energy is nonzero.
	const audioInterval = 20 * time.Millisecond
	const videoInterval = 100 * time.Millisecond
	origin := time.Now()
	nextAudio := origin.Add(time.Duration(i%100) * 200 * time.Microsecond)
	nextVideo := origin.Add(time.Duration(i%500) * 200 * time.Microsecond)
	timer := time.NewTimer(time.Until(nextAudio))
	defer timer.Stop()
	frame := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			now := time.Now()
			// Recover from brief local timer delays without flooding the SFU.
			// Skipping to now after a sustained stall makes missed input visible in the totals.
			if now.Sub(nextAudio) > 80*time.Millisecond {
				nextAudio = now.Add(-60 * time.Millisecond)
			}
			for !nextAudio.After(now) {
				if err := p.audio.WriteSample(media.Sample{Data: []byte{0xf8, 0xff, 0xfe}, Duration: audioInterval}, nil); err != nil {
					writes.Add(1)
				} else {
					p.audioSent.Add(1)
				}
				nextAudio = nextAudio.Add(audioInterval)
			}
			if p.screen != nil && !nextVideo.After(now) {
				if err := p.screen.WriteSample(media.Sample{Data: frames[frame%len(frames)], Duration: videoInterval}, nil); err != nil {
					writes.Add(1)
				} else {
					p.videoSent.Add(1)
				}
				frame++
				nextVideo = nextVideo.Add(videoInterval)
				if nextVideo.Before(now) {
					nextVideo = now.Add(videoInterval)
				}
			}
			next := nextAudio
			if p.screen != nil && nextVideo.Before(next) {
				next = nextVideo
			}
			timer.Reset(time.Until(next))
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

// Each shard keeps its own sockets open through all stages. A common Unix
// timestamp gives independent processes the same measurement start.
type mediaBarrier struct {
	dir, shard string
}

func (b mediaBarrier) ready(stage string) error {
	if b.dir == "" {
		return nil
	}
	return os.WriteFile(filepath.Join(b.dir, b.shard+"."+stage), []byte("ready\n"), 0600)
}

func (b mediaBarrier) wait(stage string) error {
	if b.dir == "" {
		return nil
	}
	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(filepath.Join(b.dir, stage))
		if err == nil && len(data) > 0 {
			seconds, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
			if err != nil {
				return fmt.Errorf("invalid %s barrier: %w", stage, err)
			}
			scheduled := time.Unix(seconds, 0)
			if scheduled.After(deadline) {
				return fmt.Errorf("%s barrier exceeds shard deadline", stage)
			}
			time.Sleep(time.Until(scheduled))
			return nil
		}
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("read %s barrier: %w", stage, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for %s barrier", stage)
}

func run() error {
	base := flag.String("base", "http://localhost:3030", "AirTalk proxy origin")
	count := flag.Int("count", 1500, "participants, must be even")
	limit := flag.Int("ramp", 48, "concurrent connection workers")
	duration := flag.Duration("hold", 20*time.Second, "media check interval after all clients join")
	mediaURL := flag.String("media-url", "", "override LiveKit URL for a local benchmark")
	directICE := flag.Bool("direct-ice", false, "omit TURN candidates for a direct-path test")
	fixture := flag.String("fixture", "screen.ivf", "640x360, 10fps VP8 screen fixture")
	barrierDir := flag.String("barrier-dir", "", "coordinate a common hold window across worker processes")
	shardName := flag.String("shard-name", "", "unique worker identifier with a coordination directory")
	flag.Parse()
	if (*barrierDir == "") != (*shardName == "") ||
		*shardName != "" && strings.Trim(*shardName, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") != "" {
		return fmt.Errorf("set a barrier directory and an alphanumeric shard name together")
	}
	barrier := mediaBarrier{dir: *barrierDir, shard: *shardName}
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
	if err := barrier.ready("matched"); err != nil {
		return err
	}
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].match.Room < ps[j].match.Room })
	mediaStart := time.Now()
	log.Printf("establishing %d WebRTC connections", *count)
	var retries atomic.Int64
	if err := parallel(ps, *limit, func(p *participant) error {
		return joinMedia(p, *mediaURL, *directICE, &retries)
	}); err != nil {
		return err
	}
	log.Printf("all %d joined LiveKit in %v (ICE retries: %d), publishing voice and %d screen tracks",
		*count, time.Since(mediaStart), retries.Load(), publishers)
	if err := barrier.ready("joined"); err != nil {
		return err
	}
	if err := barrier.wait("publish"); err != nil {
		return err
	}
	var writes atomic.Int64
	ctx, cancel := context.WithCancel(context.Background())
	var senders sync.WaitGroup
	defer func() { cancel(); senders.Wait() }()
	var started atomic.Int64
	err = parallel(ps, *limit, func(p *participant) error {
		if err := publishMedia(p); err != nil {
			return err
		}
		id := int(started.Add(1))
		senders.Go(func() { send(ctx, id, p, frames, &writes) })
		return nil
	})
	if err != nil {
		return err
	}

	if err := barrier.ready("ready"); err != nil {
		return err
	}
	if err := barrier.wait("measure"); err != nil {
		return err
	}
	log.Printf("all %d publishing, measuring simultaneous media", *count)
	audioStart, videoStart := make([]int64, len(ps)), make([]int64, len(ps))
	audioSentStart, videoSentStart := make([]int64, len(ps)), make([]int64, len(ps))
	initialWriteErrors := writes.Load()
	for i, p := range ps {
		audioStart[i], videoStart[i] = p.audioPackets.Load(), p.videoFrames.Load()
		audioSentStart[i], videoSentStart[i] = p.audioSent.Load(), p.videoSent.Load()
	}
	time.Sleep(*duration)
	cancel()
	senders.Wait()
	writeErrors := writes.Load() - initialWriteErrors
	audio, video := make([]int64, 0, len(ps)), make([]int64, 0, publishers)
	var dropped, missingAudio, missingVideo int
	minAudioSent, minVideoSent := int64(1<<62), int64(1<<62)
	for i, p := range ps {
		if p.disconnected.Load() {
			dropped++
		}
		minAudioSent = min(minAudioSent, p.audioSent.Load()-audioSentStart[i])
		if p.screen != nil {
			minVideoSent = min(minVideoSent, p.videoSent.Load()-videoSentStart[i])
		}
		a := p.audioPackets.Load() - audioStart[i]
		audio = append(audio, a)
		if a < int64((*duration/(20*time.Millisecond))*8/10) {
			missingAudio++
		}
		if !p.match.Initiator {
			v := p.videoFrames.Load() - videoStart[i]
			video = append(video, v)
			if v < int64((*duration/(100*time.Millisecond))*7/10) {
				missingVideo++
			}
		}
	}
	sort.Slice(audio, func(i, j int) bool { return audio[i] < audio[j] })
	sort.Slice(video, func(i, j int) bool { return video[i] < video[j] })
	log.Printf("RESULT participants=%d rooms=%d screenPublishers=%d hold=%s audioOK=%d/%d videoOK=%d/%d disconnects=%d writeErrors=%d audioPacketsMin/Median=%d/%d videoFramesMin/Median=%d/%d audioSentMin=%d videoSentMin=%d",
		len(ps), len(rooms), publishers, *duration, len(ps)-missingAudio, len(ps), publishers-missingVideo, publishers, dropped, writeErrors, audio[0], audio[len(audio)/2], video[0], video[len(video)/2], minAudioSent, minVideoSent)
	if missingAudio+missingVideo+dropped > 0 || writeErrors > 0 {
		return fmt.Errorf("media acceptance criteria failed")
	}
	return nil
}
func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
