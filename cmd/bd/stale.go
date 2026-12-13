package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/steveyegge/beads/internal/metrics"
	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/internal/ui"
	"github.com/steveyegge/beads/internal/utils"
)

var staleCmd = &cobra.Command{
	Use:     "stale",
	GroupID: "views",
	Short:   "Show stale issues (not updated recently)",
	Long: `Show issues that haven't been updated recently and may need attention.
This helps identify:
- In-progress issues with no recent activity (may be abandoned)
- Open issues that have been forgotten
- Issues that might be outdated or no longer relevant

--days counts whole days since the last update. --idle counts a shorter silence
(for example 45m or 3h) on in-progress issues, as the newest of the last update,
the lease heartbeat and the last comment, and adds stage, claim_session,
last_activity, idle and idle_seconds to --json rows. The two are alternatives.
Plain bd stale --days is unchanged. To find claims whose lease has run out, see
bd list --stale-claims.`,
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		evt := metrics.NewCommandEvent("stale")
		defer func() {
			if c := metrics.Global(); c != nil {
				c.CloseEventAndAdd(evt)
			}
		}()

		days, _ := cmd.Flags().GetInt("days")
		status, _ := cmd.Flags().GetString("status")
		limit, _ := cmd.Flags().GetInt("limit")
		// Normalized for the reason blockedRequestFromFlags gives: these are
		// exact-match clauses, and every sibling label filter trims its input
		// before building them.
		rawLabels, _ := cmd.Flags().GetStringSlice("label")
		rawLabelsAny, _ := cmd.Flags().GetStringSlice("label-any")
		rawExcludeLabels, _ := cmd.Flags().GetStringSlice("exclude-label")
		labels := utils.NormalizeLabels(rawLabels)
		labelsAny := utils.NormalizeLabels(rawLabelsAny)
		excludeLabels := utils.NormalizeLabels(rawExcludeLabels)
		var idle time.Duration
		if rawIdle, _ := cmd.Flags().GetString("idle"); rawIdle != "" {
			if cmd.Flags().Changed("days") {
				return HandleErrorRespectJSON("--idle and --days are alternatives; give one")
			}
			d, err := time.ParseDuration(rawIdle)
			if err != nil || d <= 0 {
				return HandleErrorRespectJSON("invalid --idle %q: expected a duration such as 45m or 3h", rawIdle)
			}
			idle = d
		} else if days < 1 {
			return HandleErrorRespectJSON("--days must be at least 1")
		}
		if status != "" && status != "open" && status != "in_progress" && status != "blocked" && status != "deferred" {
			return HandleErrorRespectJSON("invalid status '%s'. Valid values: open, in_progress, blocked, deferred", status)
		}
		if idle > 0 && status == "" {
			// Minutes of silence on an open bead are noise; --idle is about claims.
			status = "in_progress"
		}
		filter := types.StaleFilter{
			Days:          days,
			Idle:          idle,
			Status:        status,
			Limit:         limit,
			Labels:        labels,
			LabelsAny:     labelsAny,
			ExcludeLabels: excludeLabels,
		}

		if usesProxiedServer() {
			return runStaleProxiedServer(rootCtx, filter)
		}

		issues, err := store.GetStaleIssues(rootCtx, filter)
		if err != nil {
			return HandleErrorRespectJSON("%v", err)
		}
		if filter.Idle > 0 {
			comments, err := store.GetCommentsForIssues(rootCtx, staleIssueIDs(issues))
			if err != nil {
				return HandleErrorRespectJSON("%v", err)
			}
			return renderStaleIdle(issues, comments, filter.Idle)
		}
		return renderStale(issues, filter.Days)
	},
}

// staleIssueIDs returns the ids of the issues, in order.
func staleIssueIDs(issues []*types.Issue) []string {
	ids := make([]string, 0, len(issues))
	for _, is := range issues {
		ids = append(ids, is.ID)
	}
	return ids
}

// staleIdleRow is one --idle row: the issue plus how long it has been silent.
type staleIdleRow struct {
	*types.Issue
	Stage        string    `json:"stage,omitempty"`
	ClaimSession string    `json:"claim_session,omitempty"`
	LastActivity time.Time `json:"last_activity"`
	Idle         string    `json:"idle"`
	IdleSeconds  int64     `json:"idle_seconds"`
}

// buildStaleIdleRows adds each issue's stage, claiming session and last
// activity (the newest of updated_at, the lease heartbeat and a comment).
func buildStaleIdleRows(issues []*types.Issue, comments map[string][]*types.Comment, now time.Time) []staleIdleRow {
	rows := make([]staleIdleRow, 0, len(issues))
	for _, is := range issues {
		last := is.UpdatedAt
		if is.HeartbeatAt != nil && is.HeartbeatAt.After(last) {
			last = *is.HeartbeatAt
		}
		for _, c := range comments[is.ID] {
			if c != nil && c.CreatedAt.After(last) {
				last = c.CreatedAt
			}
		}
		idle := now.Sub(last)
		if idle < 0 {
			idle = 0
		}
		stage, _ := issueStage(is.Metadata)
		row := staleIdleRow{
			Issue:        is,
			Stage:        stage,
			LastActivity: last.UTC(),
			Idle:         strings.ReplaceAll(formatIdleDuration(idle), " ", ""),
			IdleSeconds:  int64(idle / time.Second),
		}
		if raw, ok := metadataMap(is.Metadata)[metaClaimSession]; ok {
			row.ClaimSession = metadataString(raw)
		}
		rows = append(rows, row)
	}
	return rows
}

// formatIdleDuration renders a silence as "45m", "3h 4m" or "2d 3h", to the
// minute (under a minute reads "0m").
func formatIdleDuration(d time.Duration) string {
	mins := int(d / time.Minute)
	switch {
	case mins >= 24*60:
		days, hours := mins/(24*60), (mins/60)%24
		if hours == 0 {
			return fmt.Sprintf("%dd", days)
		}
		return fmt.Sprintf("%dd %dh", days, hours)
	case mins >= 60:
		if mins%60 == 0 {
			return fmt.Sprintf("%dh", mins/60)
		}
		return fmt.Sprintf("%dh %dm", mins/60, mins%60)
	default:
		return fmt.Sprintf("%dm", mins)
	}
}

// renderStaleIdle prints the --idle listing: JSON rows or the text view.
func renderStaleIdle(issues []*types.Issue, comments map[string][]*types.Comment, idle time.Duration) error {
	now := time.Now()
	rows := buildStaleIdleRows(issues, comments, now)
	if jsonOutput {
		return outputJSON(rows)
	}
	displayStaleIdle(rows, idle, now)
	return nil
}

func displayStaleIdle(rows []staleIdleRow, idle time.Duration, now time.Time) {
	if len(rows) == 0 {
		fmt.Printf("\n%s No idle issues found (all active)\n\n", ui.RenderPass("✨"))
		return
	}
	fmt.Printf("\n%s Idle issues (%d with no activity for %s+):\n\n", ui.RenderWarn("⏰"), len(rows), formatIdleDuration(idle))
	for i, row := range rows {
		is := row.Issue
		fmt.Printf("%d. [%s] %s: %s\n", i+1, ui.RenderPriority(is.Priority), ui.RenderID(is.ID), is.Title)
		line := "   Status: " + ui.RenderStatus(string(is.Status))
		if row.Stage != "" {
			line += " · Stage: " + row.Stage
		}
		layout := "2006-01-02 15:04"
		if y, m, d := row.LastActivity.Local().Date(); y == now.Year() && m == now.Month() && d == now.Day() {
			layout = "15:04"
		}
		line += fmt.Sprintf(" · Idle: %s (last activity %s)", formatIdleDuration(time.Duration(row.IdleSeconds)*time.Second), row.LastActivity.Local().Format(layout))
		fmt.Println(line)
		var who []string
		if is.Assignee != "" {
			who = append(who, "Assignee: "+is.Assignee)
		}
		if row.ClaimSession != "" {
			who = append(who, "Session: "+row.ClaimSession)
		}
		if len(who) > 0 {
			fmt.Println("   " + strings.Join(who, " · "))
		}
		fmt.Println()
	}
}

func renderStale(issues []*types.Issue, days int) error {
	if jsonOutput {
		if issues == nil {
			issues = []*types.Issue{}
		}
		return outputJSON(issues)
	}
	displayStaleIssues(issues, days)
	return nil
}

func displayStaleIssues(issues []*types.Issue, days int) {
	if len(issues) == 0 {
		fmt.Printf("\n%s No stale issues found (all active)\n\n", ui.RenderPass("✨"))
		return
	}
	fmt.Printf("\n%s Stale issues (%d not updated in %d+ days):\n\n", ui.RenderWarn("⏰"), len(issues), days)
	now := time.Now()
	for i, issue := range issues {
		daysStale := int(now.Sub(issue.UpdatedAt).Hours() / 24)
		fmt.Printf("%d. [%s] %s: %s\n", i+1, ui.RenderPriority(issue.Priority), ui.RenderID(issue.ID), issue.Title)
		fmt.Printf("   Status: %s, Last updated: %d days ago\n", ui.RenderStatus(string(issue.Status)), daysStale)
		if issue.Assignee != "" {
			fmt.Printf("   Assignee: %s\n", issue.Assignee)
		}
		fmt.Println()
	}
}
func init() {
	staleCmd.Flags().IntP("days", "d", 30, "Issues not updated in this many days")
	staleCmd.Flags().String("idle", "", "In-progress issues with no activity (update, heartbeat or comment) for this long, e.g. 45m or 3h; alternative to --days")
	staleCmd.Flags().StringP("status", "s", "", "Filter by status (open|in_progress|blocked|deferred)")
	staleCmd.Flags().IntP("limit", "n", 50, "Maximum issues to show")
	staleCmd.Flags().StringSliceP("label", "l", []string{}, "Filter by labels (AND: must have ALL). Can combine with --label-any")
	staleCmd.Flags().StringSlice("label-any", []string{}, "Filter by labels (OR: must have AT LEAST ONE). Can combine with --label")
	staleCmd.Flags().StringSlice("exclude-label", []string{}, "Exclude issues that have ANY of these labels")
	// Note: --json flag is defined as a persistent flag in main.go, not here
	rootCmd.AddCommand(staleCmd)
}
