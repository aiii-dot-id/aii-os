package app

import (
	"fmt"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/store"
)

func droppedSentence(drops []store.SuccessorDrop) string {
	var items, views []string
	for _, d := range drops {
		switch d.Kind {
		case "table":
			items = append(items, fmt.Sprintf("the table %s (%s)", d.Name, droppedCount(d.Count, "row", "rows")))
		case "column":
			items = append(items, fmt.Sprintf("the column %s (%s)", d.Name, droppedCount(d.Count, "value", "values")))
		case "view":
			views = append(views, d.Name)
		}
	}
	switch len(views) {
	case 0:
	case 1:
		items = append(items, "the view "+views[0]+", which held no data of its own")
	default:
		items = append(items, "the views "+strings.Join(views, ", ")+", which held no data of their own")
	}
	if len(items) == 0 {
		return ""
	}
	return "It removed: " + droppedList(items) + "."
}

func droppedCount(n int64, one, many string) string {
	switch n {
	case 0:
		return "no " + many
	case 1:
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func droppedList(items []string) string {
	switch len(items) {
	case 1:
		return items[0]
	case 2:
		return items[0] + " and " + items[1]
	}
	return strings.Join(items[:len(items)-1], ", ") + ", and " + items[len(items)-1]
}

func (a *App) rollbackRemoved() string { return droppedSentence(a.bootDropped) }
