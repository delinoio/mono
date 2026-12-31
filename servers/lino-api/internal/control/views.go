// SPDX-License-Identifier: FSL-1.1-ALv2

package control

import (
	v1 "github.com/delinoio/mono/protos/delino/lino/v1"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/lino-api/internal/assistant"
	"github.com/delinoio/mono/servers/lino-api/internal/memory"
)

func settingsView(s assistant.Settings) *v1.Settings {
	return &v1.Settings{Proactive: s.Proactive, Topics: s.Topics, MaxConcurrent: int32(s.MaxConcurrent),
		DailyModelTurns: int32(s.DailyModelTurns), DailyResearchTurns: int32(s.DailyResearchTurns),
		QuietStart: int32(s.QuietStart), QuietEnd: int32(s.QuietEnd), TimeZone: s.TimeZone}
}

func executionView(e assistant.Execution) *v1.Execution {
	if e == (assistant.Execution{}) {
		return nil
	}
	out := &v1.Execution{OrganizationId: e.OrganizationID, RunnerProfileId: e.RunnerProfileID}
	switch e.Vendor {
	case "CODEX":
		out.Vendor = v1.Vendor_VENDOR_CODEX
	case "CLAUDE":
		out.Vendor = v1.Vendor_VENDOR_CLAUDE
	}
	return out
}

func messageView(m assistant.Message) *v1.Message {
	out := &v1.Message{MessageId: m.ID, Text: m.Text, MemoryIds: m.MemoryIDs, CreatedAt: prototime.Timestamp(m.CreatedAt)}
	switch m.Role {
	case "user":
		out.Role = v1.Role_ROLE_USER
	case "lino":
		out.Role = v1.Role_ROLE_LINO
	}
	return out
}

func taskView(t assistant.Task) *v1.Task {
	out := &v1.Task{TaskId: t.ID, Condition: t.Condition, LastResult: t.LastResult,
		BlockedReason: t.BlockedReason, SessionId: t.SessionID, MemoryIds: t.MemoryIDs,
		LastCheck: prototime.Timestamp(t.LastCheck), LastSuccess: prototime.Timestamp(t.LastSuccess), NextCheck: prototime.Timestamp(t.NextCheck),
		Deadline: prototime.Timestamp(t.Deadline), CreatedAt: prototime.Timestamp(t.CreatedAt), CheckCount: int32(t.CheckCount)}
	switch t.Status {
	case "active":
		out.Status = v1.TaskStatus_TASK_STATUS_ACTIVE
	case "paused":
		out.Status = v1.TaskStatus_TASK_STATUS_PAUSED
	case "stopped":
		out.Status = v1.TaskStatus_TASK_STATUS_STOPPED
	case "completed":
		out.Status = v1.TaskStatus_TASK_STATUS_COMPLETED
	}
	for _, r := range t.History {
		out.History = append(out.History, &v1.TaskRecord{At: prototime.Timestamp(r.At), Event: r.Event, Detail: r.Detail, SessionId: r.SessionID})
	}
	return out
}

func memoryView(m memory.Evidence) *v1.Memory {
	return &v1.Memory{MemoryId: m.ID, Title: m.Title, Original: m.Original, UserNote: m.UserNote, Inference: m.Inference,
		SourceUrl: m.SourceURL, Name: m.Name, MimeType: m.MIME, Match: m.Match, Size: m.Size, Generated: m.Generated,
		CreatedAt: prototime.Timestamp(m.CreatedAt), UpdatedAt: prototime.Timestamp(m.UpdatedAt), RelatedIds: m.RelatedIDs, ExtractedText: m.ExtractedText}
}
