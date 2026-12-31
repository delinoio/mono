// SPDX-License-Identifier: FSL-1.1-ALv2

package assistant

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	crew "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func TestConflictProposalQuietHoursAndOptOut(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.now = time.Date(2030, 7, 14, 14, 10, 0, 0, time.UTC)
	settings := f.state.Settings
	settings.Proactive = true
	settings.Topics = []string{"calendar"}
	settings.TimeZone = "Asia/Seoul"
	settings.QuietStart = 22
	settings.QuietEnd = 7
	if err := f.state.Configure(settings, f.state.Execution); err != nil {
		t.Fatal(err)
	}
	f.state.NextResearch = f.now
	f.crew.respond = func(r *crew.CreateSessionRequest) string {
		if r.Label != "Lino research" || !strings.Contains(r.FirstMessage, `"Request":"calendar"`) {
			t.Error("wrong discovery scope")
		}
		return `{"outcome":"notify","text":"The meetings appear to overlap. Reschedule?","evidence":"Two calendar invites","memoryIDs":["` + f.memory.evidence[0].ID + `","` + f.memory.evidence[1].ID + `"],"key":"meeting pair","urgent":true}`
	}
	f.tick()
	if len(f.state.Briefings) != 1 || f.state.Briefings[0].Urgent || len(f.state.Tasks) != 0 || len(f.state.Briefings[0].MemoryIDs) != 2 {
		t.Fatalf("wrong proposal: %+v", f.state.Briefings)
	}
	f.now = f.now.Add(8 * time.Hour)
	f.tick()
	if len(f.state.Briefings) != 1 || !f.state.Briefings[0].Urgent {
		t.Fatal("quiet hour release or dedup failed")
	}
	if err := f.state.MarkRead(f.state.Briefings[0].ID); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(24 * time.Hour)
	f.crew.nextState = crew.SessionState_SESSION_STATE_RUNNING
	f.tick()
	if len(f.state.Turns) != 1 {
		t.Fatal("no active discovery")
	}
	settings.Proactive = false
	if err := f.state.Configure(settings, f.state.Execution); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(24 * time.Hour)
	f.tick()
	if !f.state.NextWake().IsZero() || len(f.crew.sessions) != 0 || len(f.state.Briefings) != 1 || len(f.state.Tasks) != 0 {
		t.Fatal("background research continued without authorization")
	}
}

func TestTurnLimitsIncludeDelegationAndResearch(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.state.Settings.DailyModelTurns = 1
	f.state.Settings.Proactive = true
	f.crew.respond = func(r *crew.CreateSessionRequest) string {
		switch r.Label {
		case "Lino plan":
			return `{"action":"create","kind":"once","condition":"Investigate","text":"I will investigate."}`
		case "Lino check":
			return `{"outcome":"notify","text":"Answer","evidence":"a source","key":"answer"}`
		case "Lino research":
			return `{"outcome":"unchanged"}`
		}
		t.Error("unexpected operation")
		return ""
	}
	f.message("investigate")
	f.tick()
	f.tick()
	if f.crew.starts != 1 || len(f.state.Tasks) != 1 || f.state.Tasks[0].BlockedReason == "" || f.state.ResearchTurns != 0 {
		t.Fatal("budget did not gate delegation")
	}
	settings := f.state.Settings
	settings.DailyModelTurns = 5
	settings.DailyResearchTurns = 0
	if err := f.state.Configure(settings, f.state.Execution); err != nil {
		t.Fatal(err)
	}
	f.tick()
	if f.state.Tasks[0].Status != completed || f.crew.starts != 2 || f.state.ModelTurns != 2 || f.state.ResearchTurns != 0 {
		t.Fatal("unexpected budget accounting")
	}
	settings.DailyModelTurns = 0
	if err := f.state.Configure(settings, f.state.Execution); err != nil {
		t.Fatal(err)
	}
	f.message("hello")
	f.tick()
	f.now = f.now.Add(24 * time.Hour)
	f.tick()
	if f.crew.starts != 2 {
		t.Fatal("zero budget admitted paid work")
	}
}

func TestDeadlineWarningAndLocalRecurringReminders(t *testing.T) {
	t.Parallel()
	now := time.Date(2030, 2, 2, 10, 5, 0, 0, time.UTC)
	s := NewState()
	if err := s.createTask(now, turn{}, result{Kind: monitor, Condition: "follow up", Deadline: now.Add(2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := s.createTask(now, turn{}, result{Kind: reminder, Condition: "drink water", Next: now, EveryMinutes: 30}); err != nil {
		t.Fatal(err)
	}
	if err := s.createTask(now, turn{}, result{Kind: reminder, Condition: "cancel trial", Next: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reserve(now); err != nil {
		t.Fatal(err)
	}
	if len(s.Briefings) != 2 || s.ModelTurns != 0 || s.Tasks[2].Status != completed {
		t.Fatal("scheduled reminders need no model")
	}
	if _, err := s.reserve(now.Add(80 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(s.Briefings) != 4 || !s.Tasks[1].NextCheck.Equal(now.Add(90*time.Minute)) || !s.Tasks[0].Warned {
		t.Fatal("missed deadline warning or replayed stale reminders")
	}
	if _, err := s.reserve(now.Add(2 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if s.Tasks[0].Status != completed || len(s.Turns) != 0 || !s.Tasks[0].LastSuccess.IsZero() {
		t.Fatal("expired job ran")
	}
	if !slices.ContainsFunc(s.Tasks[0].History, func(r Record) bool { return r.Event == "expired" }) {
		t.Fatal("missing execution record")
	}
}

func TestTaskInterventionInvalidatesStaleTurn(t *testing.T) {
	t.Parallel()
	f := setup(t)
	s := &f.state
	if err := s.createTask(f.now, turn{}, result{Kind: monitor, Condition: "old"}); err != nil {
		t.Fatal(err)
	}
	id := s.Tasks[0].ID
	pending := turn{Operation: plan}
	if err := s.prepare(&pending, f.now, nil); err != nil {
		t.Fatal(err)
	}
	f.crew.nextState = crew.SessionState_SESSION_STATE_RUNNING
	f.tick()
	prior := s.Turns[0]
	if _, err := s.UpdateTask(id, "pause", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.worker.finish(t.Context(), testOwner, prior, result{Outcome: "notify", Key: "stale", Text: "obsolete"}, ""); err != nil {
		t.Fatal(err)
	}
	if len(s.Briefings) > 0 || len(s.Turns) > 0 {
		t.Fatal("cancelled result processed")
	}
	if _, err := s.UpdateTask(id, "edit", "new"); err != nil {
		t.Fatal(err)
	}
	if err := s.applyPlan(f.now, pending, result{Action: "stop", TaskID: id}); !errors.Is(err, ErrConflict) {
		t.Fatal("old plan changed edited task")
	}
	if _, err := s.UpdateTask(id, "resume", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateTask(id, "stop", ""); err != nil {
		t.Fatal(err)
	}
	f.tick()
	if !s.NextWake().IsZero() || len(f.crew.sessions) != 0 {
		t.Fatal("pending cleanup")
	}
}

func TestUntrustedResultsAreNotAuthority(t *testing.T) {
	t.Parallel()
	tests := []struct {
		op  operation
		raw string
	}{
		{research, `{"outcome":"notify","text":"buy","key":"x","evidence":"x","memoryIDs":["foreign"]}`},
		{research, `{"outcome":"notify","text":"book","key":"x","evidence":"x","action":"create"}`},
		{check, `{"outcome":"notify","text":"made up","key":"x"}`},
		{check, `{"outcome":"notify","text":"book","key":"x","evidence":"x","send":"yes"}`},
		{check, `{"outcome":"unchanged","text":"no evidence"}`},
		{plan, `{"action":"reply","text":"done"}{"action":"stop"}`},
		{recall, `{"action":"stop","text":"stop it"}`},
		{recall, `{"text":"result","memoryIDs":["foreign"]}`},
	}
	for _, tc := range tests {
		if _, err := decode(tc.raw, turn{Operation: tc.op}); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted %s", tc.raw)
		}
	}
}

func TestCorrectionAndDeletionInvalidateLinkedWork(t *testing.T) {
	t.Parallel()
	f := setup(t)
	s := &f.state
	id := f.memory.evidence[0].ID
	if err := s.createTask(f.now, turn{MemoryIDs: []string{id}}, result{Kind: monitor, Condition: "watch a linked price", Next: f.now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	s.MemoryChanged(f.memory.evidence[1].ID)
	if !s.NextWake().Equal(f.now.Add(time.Hour)) {
		t.Fatal("unrelated edit changed schedule")
	}
	s.MemoryChanged(id)
	f.crew.nextState = crew.SessionState_SESSION_STATE_RUNNING
	f.tick()
	if len(s.Turns) != 1 || s.Turns[0].SessionID == "" {
		t.Fatal("missing source-triggered check")
	}
	s.MemoryDeleted(id)
	f.tick()
	if s.Tasks[0].Status != paused || len(s.Tasks[0].MemoryIDs) != 0 || len(f.crew.sessions) != 0 || !s.NextWake().IsZero() {
		t.Fatal("work survived source deletion")
	}
}

func TestWorkspaceChangeRequiresConfirmation(t *testing.T) {
	t.Parallel()
	f := setup(t)
	if err := f.state.createTask(f.now, turn{}, result{Kind: monitor, Condition: "private watch"}); err != nil {
		t.Fatal(err)
	}
	f.message("private question")
	f.crew.nextState = crew.SessionState_SESSION_STATE_RUNNING
	f.tick()
	if f.crew.starts != 2 {
		t.Fatal("expected two concurrent sessions")
	}
	next := f.state.Execution
	next.OrganizationID = newID(t)
	if err := f.state.Configure(f.state.Settings, next); err != nil {
		t.Fatal(err)
	}
	f.tick()
	if f.crew.starts != 2 || f.crew.removals != 2 || len(f.state.Turns) != 0 || f.state.Tasks[0].Status != paused {
		t.Fatal("old requests entered the new workspace")
	}
}

func TestExpiredQueueRetainsPendingChat(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.message("a question")
	f.crew.nextState = crew.SessionState_SESSION_STATE_QUEUED
	f.tick()
	prior := f.state.Turns[0].SessionID
	f.crew.sessions[prior].State = crew.SessionState_SESSION_STATE_ENDED
	f.crew.sessions[prior].EndReason = crew.SessionEndReason_SESSION_END_REASON_QUEUE_EXPIRED
	f.now = f.now.Add(retryInterval)
	f.tick()
	if len(f.state.Turns) != 1 || f.state.Turns[0].ID == prior {
		t.Fatal("a known expiration needs a fresh session request")
	}
	f.crew.nextState = crew.SessionState_SESSION_STATE_WAITING_FOR_INPUT
	f.crew.respond = func(*crew.CreateSessionRequest) string { return `{"action":"reply","text":"connected"}` }
	f.now = f.now.Add(retryInterval)
	f.tick()
	f.tick()
	if len(f.crew.sessions) != 0 || f.crew.starts != 2 || f.state.Messages[len(f.state.Messages)-1].Text != "connected" {
		t.Fatal("chat did not resume after capacity returned")
	}
}

func TestPlanningCanStopAStalledSpecialist(t *testing.T) {
	t.Parallel()
	f := setup(t)
	for _, condition := range []string{"first", "second"} {
		if err := f.state.createTask(f.now, turn{}, result{Kind: once, Condition: condition}); err != nil {
			t.Fatal(err)
		}
	}
	f.state.Settings.Proactive = true
	f.crew.nextState = crew.SessionState_SESSION_STATE_DISCONNECTED
	f.tick()
	if f.crew.starts != 1 || f.state.ResearchTurns != 0 {
		t.Fatal("background work occupied the planning slot")
	}
	id := f.state.Tasks[0].ID
	f.crew.nextState = crew.SessionState_SESSION_STATE_WAITING_FOR_INPUT
	f.crew.respond = func(r *crew.CreateSessionRequest) string {
		if r.Label != "Lino plan" {
			t.Error("expected a planning turn")
		}
		return `{"action":"stop","taskID":"` + id + `","text":"Stopped."}`
	}
	f.now = f.now.Add(pollInterval)
	f.message("stop the first investigation")
	f.tick()
	if f.state.Tasks[0].Status != stopped || f.state.Tasks[1].CheckCount != 0 || f.state.ModelTurns != 2 || f.crew.starts != 2 {
		t.Fatal("a queued specialist displaced the stop request")
	}
}

func TestSingleSlotPrioritizesDueMessageThenContinuesBackgroundWork(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.state.Settings.MaxConcurrent = 1
	if err := f.state.createTask(f.now, turn{}, result{Kind: once, Condition: "investigate"}); err != nil {
		t.Fatal(err)
	}
	if err := f.state.schedule(f.now); err != nil {
		t.Fatal(err)
	}
	f.message("hello")
	f.crew.respond = func(r *crew.CreateSessionRequest) string { return `{"action":"reply","text":"Hello!"}` }
	f.tick()
	if f.crew.starts != 1 || f.state.Tasks[0].CheckCount != 0 || f.state.Messages[len(f.state.Messages)-1].Text != "Hello!" {
		t.Fatal("earlier specialist took the only slot")
	}
	f.now = f.now.Add(pollInterval)
	f.crew.nextState = crew.SessionState_SESSION_STATE_RUNNING
	f.tick()
	if f.crew.starts != 2 || f.state.Tasks[0].CheckCount != 1 {
		t.Fatal("specialist never got a free slot")
	}
}

func TestBackgroundQueueLeavesRoomForMessage(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.state.Settings.Proactive = true
	for range maxTurns {
		if err := f.state.createTask(f.now, turn{}, result{Kind: once, Condition: "investigate"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.state.schedule(f.now); err != nil {
		t.Fatal(err)
	}
	f.message("stop")
	if len(f.state.Turns) != maxTurns {
		t.Fatal("expected one reserved queue entry")
	}
}
