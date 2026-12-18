package progress

import (
	"testing"
	"time"
)

func at(day, hour int) time.Time {
	return time.Date(2026, 12, day, hour, 0, 0, 0, time.UTC)
}

func badge(p Progress, id string) Badge {
	for _, b := range p.Badges {
		if b.ID == id {
			return b
		}
	}
	return Badge{}
}

func TestEmptyHistory(t *testing.T) {
	p := Compute(nil, nil, at(10, 12), time.UTC)
	if p.Streak.Current != 0 || p.Streak.Best != 0 || p.Totals.Calls != 0 {
		t.Fatalf("expected empty progress, got %+v", p)
	}
	for _, b := range p.Badges {
		if b.Earned {
			t.Fatalf("badge %s should not be earned", b.ID)
		}
	}
}

func TestShortCallsDoNotCount(t *testing.T) {
	calls := []Call{{StartedAt: at(10, 12), DurationSeconds: MinCallSeconds - 1, PartnerID: "a"}}
	p := Compute(calls, nil, at(10, 13), time.UTC)
	if p.Totals.Calls != 0 || p.Streak.Current != 0 || badge(p, "first_hello").Earned {
		t.Fatalf("short call should not count: %+v", p)
	}
}

func TestStreakCountsConsecutiveDays(t *testing.T) {
	calls := []Call{
		{StartedAt: at(8, 12), DurationSeconds: 120, PartnerID: "a"},
		{StartedAt: at(9, 12), DurationSeconds: 120, PartnerID: "b"},
		{StartedAt: at(9, 18), DurationSeconds: 120, PartnerID: "b"}, // same day
		{StartedAt: at(10, 9), DurationSeconds: 120, PartnerID: "c"},
	}
	p := Compute(calls, nil, at(10, 20), time.UTC)
	if p.Streak.Current != 3 || p.Streak.Best != 3 || !p.Streak.ActiveToday {
		t.Fatalf("want 3-day active streak, got %+v", p.Streak)
	}
	if p.Totals.UniquePeople != 3 || p.Totals.Calls != 4 {
		t.Fatalf("unexpected totals %+v", p.Totals)
	}
	if b := badge(p, "on_fire"); !b.Earned || b.EarnedAt == nil || !b.EarnedAt.Equal(at(10, 9)) {
		t.Fatalf("on_fire should be earned on day 10: %+v", b)
	}
}

func TestStreakSurvivesUntilEndOfNextDay(t *testing.T) {
	calls := []Call{
		{StartedAt: at(8, 12), DurationSeconds: 120},
		{StartedAt: at(9, 12), DurationSeconds: 120},
	}
	p := Compute(calls, nil, at(10, 23), time.UTC)
	if p.Streak.Current != 2 || p.Streak.ActiveToday {
		t.Fatalf("streak should be 2 and not active today: %+v", p.Streak)
	}
	p = Compute(calls, nil, at(11, 0), time.UTC)
	if p.Streak.Current != 0 || p.Streak.Best != 2 {
		t.Fatalf("streak should have reset but best kept: %+v", p.Streak)
	}
}

func TestGapResetsRunButKeepsBest(t *testing.T) {
	calls := []Call{
		{StartedAt: at(1, 12), DurationSeconds: 120},
		{StartedAt: at(2, 12), DurationSeconds: 120},
		{StartedAt: at(3, 12), DurationSeconds: 120},
		{StartedAt: at(5, 12), DurationSeconds: 120},
	}
	p := Compute(calls, nil, at(5, 13), time.UTC)
	if p.Streak.Current != 1 || p.Streak.Best != 3 {
		t.Fatalf("want current 1 best 3, got %+v", p.Streak)
	}
}

func TestTimeZoneDecidesTheDay(t *testing.T) {
	kolkata, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Skip("tzdata missing")
	}
	// 20:00 UTC on the 8th is 01:30 on the 9th in India; 06:00 UTC on the 9th
	// is 11:30 on the 9th. Same local day, so the streak is 1, and the first
	// call was after midnight locally.
	calls := []Call{
		{StartedAt: at(8, 20), DurationSeconds: 120},
		{StartedAt: at(9, 6), DurationSeconds: 120},
	}
	p := Compute(calls, nil, at(9, 7), kolkata)
	if p.Streak.Best != 1 {
		t.Fatalf("both calls are on the same local day, got %+v", p.Streak)
	}
	if !badge(p, "night_owl").Earned {
		t.Fatal("01:30 local should earn night_owl")
	}
	// In UTC they are on different days and neither is at night.
	p = Compute(calls, nil, at(9, 7), time.UTC)
	if p.Streak.Best != 2 || badge(p, "night_owl").Earned {
		t.Fatalf("UTC view wrong: %+v", p.Streak)
	}
}

func TestDurationAndFriendBadges(t *testing.T) {
	calls := []Call{
		{StartedAt: at(1, 12), DurationSeconds: 31 * 60, PartnerID: "a"},
	}
	friends := []time.Time{at(2, 9), at(1, 8)}
	p := Compute(calls, friends, at(3, 9), time.UTC)
	if !badge(p, "deep_diver").Earned {
		t.Fatal("31-minute call should earn deep_diver")
	}
	b := badge(p, "kept_in_touch")
	if !b.Earned || !b.EarnedAt.Equal(at(1, 8)) {
		t.Fatalf("first friend badge should use earliest friendship: %+v", b)
	}
	if ic := badge(p, "inner_circle"); ic.Earned || ic.Progress != 2 || ic.Target != 5 {
		t.Fatalf("inner_circle progress wrong: %+v", ic)
	}
	if p.Totals.Minutes != 31 || p.Totals.Friends != 2 {
		t.Fatalf("totals wrong: %+v", p.Totals)
	}
}

func TestProgressIsCappedAtTarget(t *testing.T) {
	var calls []Call
	for i := 0; i < 12; i++ {
		calls = append(calls, Call{StartedAt: at(1, 0).Add(time.Duration(i) * time.Hour), DurationSeconds: 90})
	}
	p := Compute(calls, nil, at(1, 23), time.UTC)
	if b := badge(p, "regular"); !b.Earned || b.Progress != 10 {
		t.Fatalf("regular should be earned and capped: %+v", b)
	}
	if b := badge(p, "social_butterfly"); b.Earned || b.Progress != 12 {
		t.Fatalf("social_butterfly progress wrong: %+v", b)
	}
}
