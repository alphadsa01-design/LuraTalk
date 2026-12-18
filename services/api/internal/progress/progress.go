// Package progress turns a user's call history into daily streaks and badges.
//
// Everything is derived from data that already exists (conversations and
// friendships), so there is no extra table to keep in sync and deleting a
// call from history also removes it from the stats.
package progress

import (
	"sort"
	"time"
)

// MinCallSeconds is how long a call must last to count toward streaks and
// badges. It keeps instant skips from farming progress.
const MinCallSeconds = 60

// Call is one finished call from the user's point of view.
type Call struct {
	StartedAt       time.Time
	DurationSeconds int
	PartnerID       string
}

// Streak describes consecutive local days with at least one counted call.
type Streak struct {
	Current     int    `json:"current"`
	Best        int    `json:"best"`
	ActiveToday bool   `json:"activeToday"`
	LastDay     string `json:"lastDay,omitempty"` // YYYY-MM-DD in the user's time zone
}

// Totals are the raw counters shown on the progress card.
type Totals struct {
	Calls              int `json:"calls"`
	Minutes            int `json:"minutes"`
	LongestCallSeconds int `json:"longestCallSeconds"`
	UniquePeople       int `json:"uniquePeople"`
	Friends            int `json:"friends"`
}

// Badge is one achievement, earned or not.
type Badge struct {
	ID          string     `json:"id"`
	Emoji       string     `json:"emoji"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Progress    int        `json:"progress"`
	Target      int        `json:"target"`
	Earned      bool       `json:"earned"`
	EarnedAt    *time.Time `json:"earnedAt,omitempty"`
}

// Progress is the full response for GET /users/me/progress.
type Progress struct {
	Streak         Streak  `json:"streak"`
	Totals         Totals  `json:"totals"`
	Badges         []Badge `json:"badges"`
	MinCallSeconds int     `json:"minCallSeconds"`
	TimeZone       string  `json:"timeZone"`
}

type metric int

const (
	metricCalls metric = iota
	metricMinutes
	metricLongestMinutes
	metricBestStreak
	metricUniquePeople
	metricNightCalls
	metricFriends
)

type badgeDef struct {
	id, emoji, name, description string
	metric                       metric
	target                       int
}

// Order matters: it is the order the badges are shown in.
var badgeDefs = []badgeDef{
	{"first_hello", "👋", "First hello", "Finish your first call", metricCalls, 1},
	{"on_fire", "🔥", "On fire", "Talk 3 days in a row", metricBestStreak, 3},
	{"regular", "☕", "Regular", "Finish 10 calls", metricCalls, 10},
	{"deep_diver", "🌊", "Deep diver", "Have a 30-minute conversation", metricLongestMinutes, 30},
	{"night_owl", "🦉", "Night owl", "Talk to someone after midnight", metricNightCalls, 1},
	{"kept_in_touch", "🤝", "Kept in touch", "Make your first friend", metricFriends, 1},
	{"week_warrior", "⚡", "Week warrior", "Talk 7 days in a row", metricBestStreak, 7},
	{"chatterbox", "🎙️", "Chatterbox", "Spend 5 hours talking", metricMinutes, 300},
	{"explorer", "🧭", "Explorer", "Talk to 25 different people", metricUniquePeople, 25},
	{"social_butterfly", "🦋", "Social butterfly", "Finish 50 calls", metricCalls, 50},
	{"inner_circle", "💜", "Inner circle", "Have 5 friends", metricFriends, 5},
	{"unstoppable", "🏆", "Unstoppable", "Talk 30 days in a row", metricBestStreak, 30},
}

// isNight reports whether a local time falls between 00:00 and 04:59.
func isNight(t time.Time) bool { return t.Hour() < 5 }

func dayKey(t time.Time) string { return t.Format("2006-01-02") }

// Compute builds the progress report.
//
// calls may be in any order and may include short calls (they are ignored).
// friendDates are the times the user's accepted friendships were created.
// loc is the user's time zone; days and "night" are judged in it.
func Compute(calls []Call, friendDates []time.Time, now time.Time, loc *time.Location) Progress {
	if loc == nil {
		loc = time.UTC
	}

	counted := make([]Call, 0, len(calls))
	for _, c := range calls {
		if c.DurationSeconds >= MinCallSeconds {
			counted = append(counted, c)
		}
	}
	sort.Slice(counted, func(i, j int) bool { return counted[i].StartedAt.Before(counted[j].StartedAt) })

	friends := append([]time.Time(nil), friendDates...)
	sort.Slice(friends, func(i, j int) bool { return friends[i].Before(friends[j]) })

	badges := make([]Badge, len(badgeDefs))
	for i, d := range badgeDefs {
		badges[i] = Badge{ID: d.id, Emoji: d.emoji, Name: d.name, Description: d.description, Target: d.target}
	}

	var values [metricFriends + 1]int
	award := func(at time.Time) {
		for i, d := range badgeDefs {
			if badges[i].Earned || values[d.metric] < d.target {
				continue
			}
			t := at.UTC()
			badges[i].Earned = true
			badges[i].EarnedAt = &t
		}
	}

	// Replay history in order so each badge gets the moment it was earned.
	people := map[string]bool{}
	totalSeconds := 0
	longest := 0
	run, best := 0, 0
	var lastDay time.Time
	hasDay := false
	fi := 0

	for _, c := range counted {
		for fi < len(friends) && !friends[fi].After(c.StartedAt) {
			values[metricFriends]++
			award(friends[fi])
			fi++
		}

		local := c.StartedAt.In(loc)
		day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
		switch {
		case !hasDay:
			run = 1
		case day.Equal(lastDay):
			// same day, streak unchanged
		case day.Equal(lastDay.AddDate(0, 0, 1)):
			run++
		default:
			run = 1
		}
		lastDay, hasDay = day, true
		if run > best {
			best = run
		}

		values[metricCalls]++
		totalSeconds += c.DurationSeconds
		values[metricMinutes] = totalSeconds / 60
		if c.DurationSeconds > longest {
			longest = c.DurationSeconds
		}
		values[metricLongestMinutes] = longest / 60
		values[metricBestStreak] = best
		if c.PartnerID != "" {
			people[c.PartnerID] = true
		}
		values[metricUniquePeople] = len(people)
		if isNight(local) {
			values[metricNightCalls]++
		}
		award(c.StartedAt)
	}
	for ; fi < len(friends); fi++ {
		values[metricFriends]++
		award(friends[fi])
	}

	for i, d := range badgeDefs {
		p := values[d.metric]
		if p > d.target {
			p = d.target
		}
		badges[i].Progress = p
	}

	// The current streak survives until the end of the day after the last
	// call, so a user who talked yesterday still sees it (and can save it).
	streak := Streak{Best: best}
	if hasDay {
		localNow := now.In(loc)
		today := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
		streak.LastDay = dayKey(lastDay)
		if lastDay.Equal(today) {
			streak.Current = run
			streak.ActiveToday = true
		} else if lastDay.Equal(today.AddDate(0, 0, -1)) {
			streak.Current = run
		}
	}

	return Progress{
		Streak: streak,
		Totals: Totals{
			Calls:              values[metricCalls],
			Minutes:            totalSeconds / 60,
			LongestCallSeconds: longest,
			UniquePeople:       len(people),
			Friends:            len(friends),
		},
		Badges:         badges,
		MinCallSeconds: MinCallSeconds,
		TimeZone:       loc.String(),
	}
}
