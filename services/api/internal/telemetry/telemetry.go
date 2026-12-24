package telemetry

import (
	"log"
	"sync"
	"time"
)

type EventType string

const (
	EventAuthFailure       EventType = "AUTH_FAILURE"
	EventTokenFailure      EventType = "TOKEN_FAILURE"
	EventSuspiciousSession EventType = "SUSPICIOUS_SESSION"
	EventWSConnect         EventType = "WS_CONNECT"
	EventMatchQueue        EventType = "MATCH_QUEUE"
	EventUserReport        EventType = "USER_REPORT"
	EventMediaUpload       EventType = "MEDIA_UPLOAD"
	EventAIUsage           EventType = "AI_USAGE"
	EventServerError       EventType = "SERVER_ERROR"
	EventAccountBan        EventType = "ACCOUNT_BAN"
	EventAdminAction       EventType = "ADMIN_ACTION"
	EventDBAnomaly         EventType = "DB_ANOMALY"
)

// AnomalyThresholds defines limits for alert triggers (events per minute)
var AnomalyThresholds = map[EventType]int64{
	EventAuthFailure:       20,  // >20 auth failures/min
	EventTokenFailure:      30,  // >30 token failures/min
	EventSuspiciousSession: 5,   // >5 suspicious sessions/min
	EventUserReport:        15,  // >15 abuse reports/min
	EventMediaUpload:       50,  // >50 uploads/min
	EventAIUsage:           100, // >100 AI queries/min
	EventServerError:       10,  // >10 500 errors/min
	EventAccountBan:        10,  // >10 bans/min
	EventAdminAction:       30,  // >30 admin calls/min
	EventDBAnomaly:         5,   // >5 slow queries/min
}

type SystemLogEntry struct {
	ID        int64     `json:"id"`
	Type      string    `json:"type"` // "MATCH", "WS", "LIVEKIT", "SEC", "ROOM"
	Text      string    `json:"text"`
	Time      string    `json:"time"`
	Level     string    `json:"level"` // "info", "warn", "success", "error"
	Timestamp time.Time `json:"timestamp"`
}

// SecurityMonitor provides thread-safe real-time telemetry and anomaly detection
type SecurityMonitor struct {
	mu           sync.RWMutex
	eventWindows map[EventType]*[60]eventBucket
	lastAlert    map[EventType]time.Time
	alertHistory []SecurityAlert
	systemLogs   []SystemLogEntry
	logCounter   int64
}

type eventBucket struct {
	second int64
	count  int
}

type SecurityAlert struct {
	Timestamp time.Time `json:"timestamp"`
	EventType EventType `json:"eventType"`
	RateCount int       `json:"rateCount"`
	Threshold int64     `json:"threshold"`
	Severity  string    `json:"severity"` // "WARNING", "CRITICAL"
	Message   string    `json:"message"`
}

var Monitor *SecurityMonitor

func init() {
	Monitor = NewSecurityMonitor()
}

func NewSecurityMonitor() *SecurityMonitor {
	sm := &SecurityMonitor{
		eventWindows: make(map[EventType]*[60]eventBucket),
		lastAlert:    make(map[EventType]time.Time),
		alertHistory: make([]SecurityAlert, 0),
		systemLogs:   make([]SystemLogEntry, 0),
	}
	return sm
}

// RecordSystemLog adds a live real event to the system logs ring-buffer
func (sm *SecurityMonitor) RecordSystemLog(logType, text, level string) {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	sm.logCounter++
	entry := SystemLogEntry{
		ID:        sm.logCounter,
		Type:      logType,
		Text:      text,
		Time:      "Just now",
		Level:     level,
		Timestamp: time.Now(),
	}

	if len(sm.systemLogs) < 100 {
		sm.systemLogs = append(sm.systemLogs, SystemLogEntry{})
	}
	copy(sm.systemLogs[1:], sm.systemLogs)
	sm.systemLogs[0] = entry
}

// GetSystemLogs returns the latest live system event logs
func (sm *SecurityMonitor) GetSystemLogs() []SystemLogEntry {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	now := time.Now()
	res := make([]SystemLogEntry, len(sm.systemLogs))
	for i, entry := range sm.systemLogs {
		diff := now.Sub(entry.Timestamp)
		timeStr := "Just now"
		if diff >= time.Minute {
			timeStr = diff.Truncate(time.Minute).String() + " ago"
		} else if diff >= time.Second*5 {
			timeStr = diff.Truncate(time.Second).String() + " ago"
		}
		entry.Time = timeStr
		res[i] = entry
	}
	return res
}

// RecordEvent logs an occurrence and evaluates if a security anomaly spike is active
func (sm *SecurityMonitor) RecordEvent(eventType EventType, metadata ...string) {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	msg := ""
	if len(metadata) > 0 {
		msg = metadata[0]
	}

	now := time.Now()
	buckets := sm.eventWindows[eventType]
	if buckets == nil {
		buckets = new([60]eventBucket)
		sm.eventWindows[eventType] = buckets
	}
	second := now.Unix()
	bucket := &buckets[second%int64(len(buckets))]
	if bucket.second != second {
		*bucket = eventBucket{second: second}
	}
	bucket.count++

	threshold, hasThreshold := AnomalyThresholds[eventType]
	if !hasThreshold || now.Sub(sm.lastAlert[eventType]) < time.Minute {
		return
	}
	count := countEvents(buckets, second)
	if int64(count) > threshold {
		sm.lastAlert[eventType] = now
		alert := SecurityAlert{
			Timestamp: now,
			EventType: eventType,
			RateCount: count,
			Threshold: threshold,
			Severity:  "CRITICAL",
			Message:   msg,
		}
		sm.alertHistory = append(sm.alertHistory, alert)
		if len(sm.alertHistory) > 100 {
			sm.alertHistory = sm.alertHistory[len(sm.alertHistory)-100:]
		}

		log.Printf("[SECURITY ALERT: SPIKE_DETECTED] type=%s rate=%d/min threshold=%d/min metadata=%s",
			eventType, count, threshold, metadata)
	}
}

// GetMetrics returns snapshot of current rates and recent alerts
func (sm *SecurityMonitor) GetMetrics() (map[string]int, []SecurityAlert) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	now := time.Now().Unix()
	rates := make(map[string]int, len(sm.eventWindows))
	for eventType, buckets := range sm.eventWindows {
		rates[string(eventType)] = countEvents(buckets, now)
	}

	alertsCopy := make([]SecurityAlert, len(sm.alertHistory))
	copy(alertsCopy, sm.alertHistory)

	return rates, alertsCopy
}

func countEvents(buckets *[60]eventBucket, now int64) int {
	total := 0
	for _, bucket := range buckets {
		if bucket.second <= now && bucket.second > now-int64(len(buckets)) {
			total += bucket.count
		}
	}
	return total
}
