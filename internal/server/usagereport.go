package server

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ai-whiteboard/internal/model"
)

// UsageReport answers get_usage: every usable agent and Claude account with all its rows, as the
// Plan usage panel shows them, the caller's own (own) marked. Each agent is checked as the panel
// checks it (a check runs when the newest is older than the shared minute), side by side. A check
// that fails is answered with the last reading and the reason, never with nothing.
func (s *Server) UsageReport(ctx context.Context, own model.AgentKind) string {
	kinds := s.App.Agents.List()
	type answer struct {
		usage model.PlanUsage
		err   error
	}
	got := make([]answer, len(kinds))
	done := make(chan int, len(kinds))
	for i, kind := range kinds {
		go func() {
			got[i].usage, got[i].err = s.readUsage(ctx, kind, false)
			done <- i
		}()
	}
	for range kinds {
		<-done
	}
	now := time.Now()
	var b strings.Builder
	b.WriteString("Plan usage, as the app's Plan usage panel shows it. Each row is one limit: the share used, when it resets and how old that number is.\n")
	for i, kind := range kinds {
		b.WriteString("\n" + s.App.Agents.Name(kind))
		if kind == own {
			b.WriteString(" (YOURS: what you draw on)")
		}
		b.WriteString(" [" + string(kind) + "]\n")
		usage, err := got[i].usage, got[i].err
		if err != nil {
			last, ok := s.lastReading(kind)
			if !ok {
				fmt.Fprintf(&b, "  The check failed and there is no earlier reading: %s\n", err)
				continue
			}
			fmt.Fprintf(&b, "  The check failed (%s); this is the last reading.\n", err)
			usage = last
		}
		writeUsage(&b, usage, now)
	}
	return b.String()
}

func writeUsage(b *strings.Builder, u model.PlanUsage, now time.Time) {
	if !u.Plan {
		note := u.Note
		if note == "" {
			note = "No plan limits are reported."
		}
		fmt.Fprintf(b, "  No plan limits: %s\n", note)
		return
	}
	binding := false
	for _, l := range u.Limits {
		binding = binding || l.Active
	}
	for _, l := range u.Limits {
		fmt.Fprintf(b, "  - %s: %.0f%% used", l.Label, l.Percent)
		if l.Detail != "" {
			fmt.Fprintf(b, " (%s)", l.Detail)
		}
		if !l.ResetsAt.IsZero() {
			fmt.Fprintf(b, ", resets in %s (%s)", words(l.ResetsAt.Sub(now)), l.ResetsAt.Format(time.RFC3339))
		} else {
			b.WriteString(", reset time not reported")
		}
		asOf := l.AsOf
		if asOf.IsZero() {
			asOf = u.FetchedAt
		}
		if !asOf.IsZero() {
			fmt.Fprintf(b, ", number from %s ago", words(now.Sub(asOf)))
		}
		if l.Active {
			b.WriteString(" [BINDS NOW]")
		}
		b.WriteString("\n")
	}
	if !binding {
		b.WriteString("  No limit binds right now.\n")
	}
	if u.Note != "" {
		fmt.Fprintf(b, "  Note: %s\n", u.Note)
	}
}

// words says a duration roughly: "40s", "12 min", "3 h 5 min", "2 d 4 h"; "0s" when it is not positive.
func words(d time.Duration) string {
	if d < time.Second {
		return "0s"
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%d d %d h", int(d.Hours())/24, int(d.Hours())%24)
}
