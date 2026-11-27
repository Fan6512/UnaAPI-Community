package risk

import (
	"context"
	"sort"
	"time"
)

func (s *MemoryStore) ListAdminRiskEvents(_ context.Context, query EventQuery) ([]Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := make([]Event, 0, query.Limit)
	for i := len(s.events) - 1; i >= 0 && len(items) < query.Limit; i-- {
		value := s.events[i]
		if query.Status != "" && value.Status != query.Status || query.RiskLevel != "" && value.RiskLevel != query.RiskLevel || query.AssignedTo != "" && (value.AssignedTo == nil || *value.AssignedTo != query.AssignedTo) {
			continue
		}
		items = append(items, value)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items, nil
}

func (s *MemoryStore) ApplyRiskEventCommand(_ context.Context, command EventCommand) (Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.events {
		if s.events[i].ID != command.EventID {
			continue
		}
		current := s.events[i]
		if current.Version != command.ExpectedVersion {
			return Event{}, ErrEventConflict
		}
		next := current
		switch command.Action {
		case EventAccept:
			if current.Status != EventOpen {
				return Event{}, ErrInvalidEventMove
			}
			next.Status, next.AssignedTo = EventInReview, pointerString(command.Actor.UserID)
		case EventAssign:
			if current.Status != EventOpen && current.Status != EventInReview {
				return Event{}, ErrInvalidEventMove
			}
			next.Status, next.AssignedTo = EventInReview, pointerString(command.AssigneeID)
		case EventResolve:
			if !CanTransitionEventStatus(current.Status, EventResolved) {
				return Event{}, ErrInvalidEventMove
			}
			next.Status, next.ResolvedBy, next.ResolvedAt, next.Resolution = EventResolved, pointerString(command.Actor.UserID), pointerTime(command.At), command.Resolution
		case EventDismiss:
			if !CanTransitionEventStatus(current.Status, EventDismissed) {
				return Event{}, ErrInvalidEventMove
			}
			next.Status, next.ResolvedBy, next.ResolvedAt, next.Resolution = EventDismissed, pointerString(command.Actor.UserID), pointerTime(command.At), command.Resolution
		default:
			return Event{}, ErrAdminValidation
		}
		next.Version++
		s.events[i] = next
		actorID := command.Actor.UserID
		s.audits = append(s.audits, withAuditDefaults(AuditLog{ActorUserID: &actorID, ActorRole: command.Actor.Role, Action: "risk.event." + string(command.Action), ResourceType: "risk_event", ResourceID: eventResourceID(command.EventID), Reason: command.Reason, Outcome: AuditSucceeded, ResourceVersion: next.Version, Before: map[string]any{"status": current.Status, "version": current.Version, "assigned_to": current.AssignedTo}, After: map[string]any{"status": next.Status, "version": next.Version, "assigned_to": next.AssignedTo}, RequestID: command.Actor.RequestID, IP: command.Actor.IP, CreatedAt: command.At}))
		return next, nil
	}
	return Event{}, ErrEventNotFound
}

func pointerString(value string) *string     { return &value }
func pointerTime(value time.Time) *time.Time { return &value }
