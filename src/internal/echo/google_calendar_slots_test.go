package echo

import (
	"reflect"
	"testing"
	"time"

	"github.com/project-weave/weave-api/src/internal/types/event"
)

func TestGoogleCalendarSlotsUseEachPollDate(t *testing.T) {
	poll := googleCalendarTestPoll(t, "America/New_York", "23:30:00", "00:00:00", "2025-03-09", "2025-03-08", "2025-03-08")
	slots, err := googleCalendarSlots(poll)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(slots))
	for _, slot := range slots {
		got = append(got, slot.Key+" "+slot.Start.Format(time.RFC3339)+" "+slot.End.Format(time.RFC3339))
	}
	want := []string{
		"2025-03-08 23:30:00 2025-03-09T04:30:00Z 2025-03-09T05:00:00Z",
		"2025-03-09 23:30:00 2025-03-10T03:30:00Z 2025-03-10T04:00:00Z",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("slots = %v, want %v", got, want)
	}
}

func TestGoogleCalendarSlotsSkipUnrepresentableDSTTimes(t *testing.T) {
	for _, test := range []struct {
		date string
		want []string
	}{
		{"2025-03-09", []string{"00:00:00", "00:30:00", "01:00:00", "03:00:00", "03:30:00"}},
		{"2025-11-02", []string{"00:00:00", "02:00:00", "02:30:00", "03:00:00", "03:30:00"}},
	} {
		t.Run(test.date, func(t *testing.T) {
			poll := googleCalendarTestPoll(t, "America/New_York", "00:00:00", "04:00:00", test.date)
			slots, err := googleCalendarSlots(poll)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, 0, len(slots))
			for _, slot := range slots {
				got = append(got, slot.Key[len(test.date)+1:])
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("slots = %v, want %v", got, test.want)
			}
		})
	}
}

func googleCalendarTestPoll(t *testing.T, zone, start, end string, dates ...string) *event.Event {
	t.Helper()
	poll := &event.Event{
		IsSpecificDates: true,
		TimeZone:        zone,
		StartTime:       event.EventTime{Time: googleCalendarTestTime(t, time.TimeOnly, start)},
		EndTime:         event.EventTime{Time: googleCalendarTestTime(t, time.TimeOnly, end)},
	}
	for _, date := range dates {
		poll.Dates = append(poll.Dates, event.EventDate{Time: googleCalendarTestTime(t, time.DateOnly, date)})
	}
	return poll
}

func googleCalendarTestTime(t *testing.T, layout, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(layout, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}
