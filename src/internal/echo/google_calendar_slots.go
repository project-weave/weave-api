package echo

import (
	"sort"
	"time"

	"github.com/project-weave/weave-api/src/internal/types/event"
)

const calendarSlotDuration = 30 * time.Minute

type calendarSlot struct {
	Key   string
	Start time.Time
	End   time.Time
}

func googleCalendarSlots(poll *event.Event) ([]calendarSlot, error) {
	location, err := time.LoadLocation(poll.TimeZone)
	if err != nil {
		return nil, err
	}

	dates := append([]event.EventDate(nil), poll.Dates...)
	sort.Slice(dates, func(i, j int) bool { return dates[i].Before(dates[j].Time) })

	var slots []calendarSlot
	seen := make(map[string]bool, len(dates))
	for _, date := range dates {
		key := date.String()
		if seen[key] {
			continue
		}
		seen[key] = true

		year, month, day := date.Date()
		startHour, startMin, startSec := poll.StartTime.Clock()
		endHour, endMin, endSec := poll.EndTime.Clock()
		// Use UTC for the wall-clock sequence so DST cannot add or remove grid rows.
		wallStart := time.Date(year, month, day, startHour, startMin, startSec, 0, time.UTC)
		wallEnd := time.Date(year, month, day, endHour, endMin, endSec, 0, time.UTC)
		if endHour == 0 && endMin == 0 && endSec == 0 {
			wallEnd = wallEnd.AddDate(0, 0, 1)
		}
		for wall := wallStart; !wall.Add(calendarSlotDuration).After(wallEnd); wall = wall.Add(calendarSlotDuration) {
			start, startOK := resolveCalendarWallTime(wall, location)
			end, endOK := resolveCalendarWallTime(wall.Add(calendarSlotDuration), location)
			if startOK && endOK && end.Sub(start) == calendarSlotDuration {
				slots = append(slots, calendarSlot{Key: wall.Format(time.DateTime), Start: start, End: end})
			}
		}
	}
	return slots, nil
}

func resolveCalendarWallTime(wall time.Time, location *time.Location) (time.Time, bool) {
	local := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), 0, location)
	zoneStart, zoneEnd := local.ZoneBounds()
	neighbors := []time.Time{local}
	if !zoneStart.IsZero() {
		neighbors = append(neighbors, zoneStart.Add(-time.Nanosecond))
	}
	if !zoneEnd.IsZero() {
		neighbors = append(neighbors, zoneEnd)
	}

	var match time.Time
	found := false
	for _, neighbor := range neighbors {
		_, offset := neighbor.In(location).Zone()
		candidate := wall.Add(-time.Duration(offset) * time.Second)
		_, actualOffset := candidate.In(location).Zone()
		if actualOffset != offset {
			continue
		}
		if found && !candidate.Equal(match) {
			return time.Time{}, false
		}
		match, found = candidate, true
	}
	return match, found
}

func googleAvailableSlots(slots []calendarSlot, busy []googleBusyInterval) []string {
	sort.Slice(busy, func(i, j int) bool { return busy[i].Start.Before(busy[j].Start) })

	available := make([]string, 0, len(slots))
	firstBusy := 0
	for _, slot := range slots {
		for firstBusy < len(busy) && !slot.Start.Before(busy[firstBusy].End) {
			firstBusy++
		}
		if firstBusy == len(busy) || !busy[firstBusy].Start.Before(slot.End) {
			available = append(available, slot.Key)
		}
	}
	return available
}
