package calendar

import (
	"context"
	"time"

	"github.com/teambition/rrule-go"
)

type transition struct {
	wall     time.Time
	from, to int
}

// offsetAt projects timezone observances onto the local wall-clock timeline.
// During a gap it reports the prior offset, and during an overlap the first occurrence.
func (z zone) offsetAt(wall time.Time, at string, work *recurrenceWork) (int, bool, error) {
	if len(z.observances) == 0 {
		return 0, true, nil
	}
	var latest, earliest transition
	for _, observance := range z.observances {
		if err := work.consume(at); err != nil {
			return 0, false, err
		}
		first, candidate, err := observance.transitionsAt(wall, at, work)
		if err != nil {
			return 0, false, err
		}
		if earliest.wall.IsZero() || first.wall.Before(earliest.wall) {
			earliest = first
		}
		if candidate.wall.After(latest.wall) {
			latest = candidate
		} else if !candidate.wall.IsZero() && candidate.wall.Equal(latest.wall) &&
			(candidate.from != latest.from || candidate.to != latest.to) {
			return 0, false, invalidCalendar(at, "timezone has conflicting observances")
		}
	}
	if latest.wall.IsZero() {
		return earliest.from, true, nil
	}
	if gap := latest.to - latest.from; gap > 0 && wall.Before(latest.wall.Add(time.Duration(gap)*time.Second)) {
		return latest.from, false, nil
	}
	return latest.to, true, nil
}

func (o observance) transitionsAt(wall time.Time, at string, work *recurrenceWork) (transition, transition, error) {
	start := getProperty(o.properties, "dtstart")
	from, _ := offsetSeconds(getProperty(o.properties, "tzoffsetfrom").values[0])
	to, _ := offsetSeconds(getProperty(o.properties, "tzoffsetto").values[0])
	begin, err := parseWall(start.values[0])
	if err != nil {
		return transition{}, transition{}, invalidCalendar(at, "invalid observance start")
	}
	first := transition{wall: begin, from: from, to: to}
	latest := transition{}
	consider := func(value time.Time) {
		if value.Before(first.wall) {
			first.wall = value
		}
		if !value.After(wall) && value.After(latest.wall) {
			latest = transition{wall: value, from: from, to: to}
		}
	}
	consider(begin)
	for _, p := range o.properties {
		if p.name != "rdate" {
			continue
		}
		for _, value := range p.values {
			if err := work.consume(at); err != nil {
				return transition{}, transition{}, err
			}
			date, err := parseWall(value)
			if err != nil {
				return transition{}, transition{}, invalidCalendar(at, "invalid observance date")
			}
			consider(date)
		}
	}
	rule := getProperty(o.properties, "rrule")
	if len(rule.values) == 0 || wall.Before(begin) {
		return first, latest, nil
	}

	option, err := rrule.StrToROption(rule.values[0])
	if err != nil {
		return transition{}, transition{}, invalidCalendar(at, "invalid observance rule")
	}
	until := wall
	if !option.Until.IsZero() {
		until = wallMin(wall, option.Until.Add(time.Duration(from)*time.Second))
	}
	if until.Before(begin) {
		return first, latest, nil
	}
	if exceedsSearchBudget(*option, begin, until) {
		return transition{}, transition{}, resourceLimit(at, "timezone observance exceeds the search limit")
	}
	option.Dtstart, option.Until = begin, until
	r, err := rrule.NewRRule(*option)
	if err != nil {
		return transition{}, transition{}, invalidCalendar(at, "invalid observance rule")
	}
	next := r.Iterator()
	for {
		if err := work.consume(at); err != nil {
			return transition{}, transition{}, err
		}
		value, ok := next()
		if !ok {
			return first, latest, nil
		}
		consider(value)
	}
}

func (z zone) endsAfter(start, end locatedProperty) (bool, error) {
	work := recurrenceWork{ctx: context.Background(), remaining: recurrenceBudget}
	left, err := z.actualTime(start, &work)
	if err != nil {
		return false, err
	}
	right, err := z.actualTime(end, &work)
	if err != nil {
		return false, err
	}
	return right.After(left), nil
}

func (z zone) actualTime(value locatedProperty, work *recurrenceWork) (time.Time, error) {
	wall, err := parseWall(value.values[0])
	if err != nil {
		return time.Time{}, invalidCalendar(value.pointer, "invalid local time")
	}
	offset, _, err := z.offsetAt(wall, value.pointer, work)
	return wall.Add(-time.Duration(offset) * time.Second), err
}

func wallMin(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
