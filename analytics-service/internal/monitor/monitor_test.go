package monitor

import (
	"testing"
	"time"
)

func TestCompare(t *testing.T) {
	cases := []struct {
		v    float64
		comp string
		th   float64
		want bool
	}{
		{10, "gt", 10, false},
		{10.1, "gt", 10, true},
		{10, "gte", 10, true},
		{0, "lte", 0, true},
		{1, "lte", 0, false},
		{5, "eq", 5, true},
		{5, "neq", 5, false},
		{0, "always", 999, true},
	}
	for _, tc := range cases {
		if got := Compare(tc.v, tc.comp, tc.th); got != tc.want {
			t.Fatalf("Compare(%v, %q, %v) = %v, want %v", tc.v, tc.comp, tc.th, got, tc.want)
		}
	}
}

func TestDecideTransitionStateMachine(t *testing.T) {
	now := time.Date(2026, 12, 23, 11, 0, 0, 0, time.UTC)

	// 连续命中 2 次才报警
	r := MonitorRule{State: StateOK, ConsecutiveHits: 2, CooldownMinutes: 30, NotifyOnRecover: true}
	tr1 := DecideTransition(r, true, now, false)
	if tr1.NewState != StateOK || tr1.NewConsecutive != 1 || tr1.ShouldNotify {
		t.Fatalf("hit 1 should stay ok without notify: %+v", tr1)
	}
	r.State, r.ConsecutiveCount = tr1.NewState, tr1.NewConsecutive
	tr2 := DecideTransition(r, true, now.Add(time.Minute), false)
	if tr2.NewState != StateFiring || tr2.EventType != EventFiring || !tr2.ShouldNotify {
		t.Fatalf("hit 2 should fire and notify: %+v", tr2)
	}

	// 冷却期内持续命中跳过推送
	notifiedAt := now.Add(time.Minute)
	r.State, r.ConsecutiveCount, r.LastNotifiedAt = StateFiring, 2, &notifiedAt
	tr3 := DecideTransition(r, true, now.Add(5*time.Minute), false)
	if tr3.ShouldNotify || tr3.SkippedReason != NotifySkippedCooldown {
		t.Fatalf("cooldown hit should skip notify: %+v", tr3)
	}

	// 静默期间跳过推送
	mutedUntil := now.Add(time.Hour)
	r.MutedUntil = &mutedUntil
	r.LastNotifiedAt = nil
	trMuted := DecideTransition(r, true, now.Add(2*time.Minute), false)
	if trMuted.ShouldNotify || trMuted.SkippedReason != NotifySkippedMuted {
		t.Fatalf("muted rule should skip notify: %+v", trMuted)
	}

	// 恢复自动通知
	r.MutedUntil = nil
	trRec := DecideTransition(r, false, now.Add(10*time.Minute), false)
	if trRec.NewState != StateOK || trRec.EventType != EventRecovered || !trRec.ShouldNotify {
		t.Fatalf("recover should transition ok and notify: %+v", trRec)
	}
}

func TestIsDigestDue(t *testing.T) {
	sh := time.FixedZone("CST", 8*3600)
	r := MonitorRule{TemplateCode: TplDailyDigest, Config: map[string]any{"schedule_time": "09:30"}}

	before := time.Date(2026, 12, 23, 9, 29, 0, 0, sh)
	if isDigestDue(r, before) {
		t.Fatal("should not be due before schedule_time")
	}
	atTime := time.Date(2026, 12, 23, 9, 30, 0, 0, sh)
	if !isDigestDue(r, atTime) {
		t.Fatal("should be due at schedule_time")
	}
	firedToday := time.Date(2026, 12, 23, 9, 31, 0, 0, sh)
	r.LastFiredAt = &firedToday
	if isDigestDue(r, atTime.Add(time.Hour)) {
		t.Fatal("should not fire twice on the same day")
	}
	nextDay := time.Date(2026, 12, 24, 9, 35, 0, 0, sh)
	if !isDigestDue(r, nextDay) {
		t.Fatal("should be due next day")
	}
}

func TestValidateRuleSemanticSQL(t *testing.T) {
	bad := MonitorRule{
		Name:            "坏 SQL",
		GameID:          1,
		RuleType:        RuleTypeSemanticSQL,
		CustomSQL:       "DROP TABLE v_roles",
		Comparator:      "gt",
		IntervalSeconds: 300,
	}
	if err := ValidateRule(&bad, 60, nil); err == nil {
		t.Fatal("expected DROP SQL to be rejected")
	}

	good := MonitorRule{
		Name:            "在线降 0",
		GameID:          1,
		RuleType:        RuleTypeSemanticSQL,
		CustomSQL:       "SELECT sum(online_count) AS metric_value FROM v_server_online",
		Comparator:      "lte",
		Threshold:       0,
		IntervalSeconds: 300,
	}
	if err := ValidateRule(&good, 60, nil); err != nil {
		t.Fatalf("expected valid v_server_online SQL, got: %v", err)
	}
}
