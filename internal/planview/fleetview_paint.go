package planview

import (
	"fmt"
	"path/filepath"

	"dm/internal/plan"
)

// The plan fleet's own row facts: the project labels its rows carry. The row
// vocabulary itself, the runs, the boxes and the status colours, lives in
// internal/tui, which both fleet views paint with.

// fleetRepoOf labels one repo: the plan's project when it set one, else the
// repo directory's name. A plan that names no repo has no label.
func fleetRepoOf(project, repo string) string {
	if project != "" {
		return project
	}
	if repo == "" {
		return ""
	}
	return filepath.Base(repo)
}

// fleetRepoLabel labels the repo one row belongs to. The project lives on the
// encounter, so the row's own repo picks the encounter: two roots can hold an
// encounter of the same name in different repos. A row whose encounter is not in
// the model falls back to its repo alone.
func fleetRepoLabel(model plan.FleetModel, row plan.FleetRow) string {
	for _, enc := range model.Encounters {
		if enc.Name == row.Encounter && enc.Repo == row.Repo {
			return fleetRepoOf(enc.Project, enc.Repo)
		}
	}
	return fleetRepoOf("", row.Repo)
}

// fleetRepoLabels is every repo the model spans. It is derived from the
// encounters, so the header count and the column agree, and a broken encounter,
// which names no repo, adds nothing.
func fleetRepoLabels(model plan.FleetModel) map[string]bool {
	labels := map[string]bool{}
	for _, enc := range model.Encounters {
		if label := fleetRepoOf(enc.Project, enc.Repo); label != "" {
			labels[label] = true
		}
	}
	return labels
}

// multiRepo reports whether the model spans more than one repo. Only then does
// the frame paint the repo column and the repo count: a single repo, which is
// every fleet before --all, draws the frame it always did.
func (m fleetViewModel) multiRepo() bool {
	return len(fleetRepoLabels(m.model)) > 1
}

// fleetCountsLine is the header's right side: how much the view holds, and the
// repo count once the aggregate spans more than one.
func fleetCountsLine(model plan.FleetModel) string {
	line := fmt.Sprintf("%d encounters · %d units", len(model.Encounters), len(model.Rows))
	if n := len(fleetRepoLabels(model)); n > 1 {
		line += fmt.Sprintf(" · %d repos", n)
	}
	return line
}
