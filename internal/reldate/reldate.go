package reldate

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	dayLayout   = "2 January 2006"
	monthLayout = "January 2006"
	yearLayout  = "2006"
	daysPerWeek = 7
)

var phrase = regexp.MustCompile(`(?i)\b(?:` +
	`(?P<day>yesterday|last night|today|tonight|this morning|tomorrow)` +
	`|(?P<turn>last|next) (?P<period>week|weekend|month|year|monday|tuesday|wednesday|thursday|friday|saturday|sunday)` +
	`|(?P<count>a|an|one|two|three|four|five|six|seven|eight|nine|ten|\d{1,3}) (?P<unit>day|week|month|year)s? ago` +
	`)\b`)

var (
	dayGroup    = phrase.SubexpIndex("day")
	turnGroup   = phrase.SubexpIndex("turn")
	periodGroup = phrase.SubexpIndex("period")
	countGroup  = phrase.SubexpIndex("count")
	unitGroup   = phrase.SubexpIndex("unit")
)

var dayOffsets = map[string]int{"yesterday": -1, "last night": -1, "today": 0, "tonight": 0, "this morning": 0, "tomorrow": 1}

var numbers = map[string]int{
	"a": 1, "an": 1, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10,
}

var weekdays = map[string]time.Weekday{
	"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday, "wednesday": time.Wednesday,
	"thursday": time.Thursday, "friday": time.Friday, "saturday": time.Saturday,
}

func Annotate(text string, said time.Time) string {
	matches := phrase.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	var out strings.Builder
	written := 0
	for _, match := range matches {
		end := match[1]
		if isPossessive(text[end:]) || strings.HasPrefix(text[end:], " (") {
			continue
		}
		out.WriteString(text[written:end])
		out.WriteString(" (" + resolve(text, match, said) + ")")
		written = end
	}
	out.WriteString(text[written:])
	return out.String()
}

func isPossessive(rest string) bool {
	return strings.HasPrefix(rest, "'s") || strings.HasPrefix(rest, "’s")
}

func resolve(text string, match []int, said time.Time) string {
	group := func(index int) string {
		if match[2*index] < 0 {
			return ""
		}
		return strings.ToLower(text[match[2*index]:match[2*index+1]])
	}
	if day := group(dayGroup); day != "" {
		return said.AddDate(0, 0, dayOffsets[day]).Format(dayLayout)
	}
	if period := group(periodGroup); period != "" {
		return resolvePeriod(period, group(turnGroup) == "next", said)
	}
	return resolveAgo(parseCount(group(countGroup)), group(unitGroup), said)
}

func parseCount(word string) int {
	if count, ok := numbers[word]; ok {
		return count
	}
	count, _ := strconv.Atoi(word)
	return count
}

func resolvePeriod(period string, isNext bool, said time.Time) string {
	step, side := -1, "before"
	if isNext {
		step, side = 1, "after"
	}
	switch period {
	case "week", "weekend":
		return "the " + period + " " + side + " " + said.Format(dayLayout)
	case "month":
		return shiftMonths(said, step).Format(monthLayout)
	case "year":
		return shiftMonths(said, step*12).Format(yearLayout)
	}
	return nearestWeekday(said, weekdays[period], isNext).Format(dayLayout)
}

func resolveAgo(count int, unit string, said time.Time) string {
	switch unit {
	case "day":
		return said.AddDate(0, 0, -count).Format(dayLayout)
	case "week":
		return "around " + said.AddDate(0, 0, -count*daysPerWeek).Format(dayLayout)
	case "month":
		return "around " + shiftMonths(said, -count).Format(monthLayout)
	}
	return "around " + shiftMonths(said, -count*12).Format(yearLayout)
}

func shiftMonths(from time.Time, months int) time.Time {
	return time.Date(from.Year(), from.Month()+time.Month(months), 1, 0, 0, 0, 0, from.Location())
}

func nearestWeekday(from time.Time, day time.Weekday, isNext bool) time.Time {
	ahead := (int(day-from.Weekday()) + daysPerWeek) % daysPerWeek
	if isNext {
		if ahead == 0 {
			ahead = daysPerWeek
		}
		return from.AddDate(0, 0, ahead)
	}
	return from.AddDate(0, 0, ahead-daysPerWeek)
}
