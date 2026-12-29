package engine

import (
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // scratch images have no system zoneinfo

	"github.com/RC-CHN/GroundWire/internal/web"
)

type window struct {
	now, after, before time.Time
	loc                *time.Location
	span               time.Duration
}

func parseWindow(r SearchRequest, now time.Time) (window, error) {
	w := window{now: now, loc: time.UTC}
	if r.Timezone != "" {
		loc, err := time.LoadLocation(r.Timezone)
		if err != nil || r.Timezone == "Local" {
			return w, fmt.Errorf("%w: invalid timezone", ErrInput)
		}
		w.loc = loc
	}
	var err error
	for _, b := range []struct {
		raw  string
		dest *time.Time
	}{{r.After, &w.after}, {r.Before, &w.before}} {
		if b.raw == "" {
			continue
		}
		*b.dest, err = time.ParseInLocation(time.DateOnly, b.raw, w.loc)
		if err != nil {
			*b.dest, err = time.Parse(time.RFC3339, b.raw)
		}
		if err != nil || b.dest.IsZero() {
			return w, fmt.Errorf("%w: use YYYY-MM-DD or RFC3339", ErrInput)
		}
	}
	if !w.before.IsZero() && !w.after.Before(w.before) {
		return w, fmt.Errorf("%w: before must follow after", ErrInput)
	}
	if raw := r.Freshness; raw != "" {
		if d, ok := strings.CutSuffix(raw, "d"); ok {
			days, e := strconv.Atoi(d)
			if e == nil && days > 0 && days <= 3650 {
				w.span = time.Duration(days) * 24 * time.Hour
			}
		} else {
			w.span, err = time.ParseDuration(raw)
		}
		if err != nil || w.span < time.Minute || w.span > 3650*24*time.Hour {
			return w, fmt.Errorf("%w: freshness between 1m and 3650d", ErrInput)
		}
	}
	return w, nil
}
func (w window) bounded() bool { return !w.after.IsZero() || !w.before.IsZero() }
func (w window) accepts(t time.Time) bool {
	if !w.bounded() {
		return true
	}
	return !t.IsZero() && !t.Before(w.after) && (w.before.IsZero() || t.Before(w.before))
}

var absolute = regexp.MustCompile(`(?i)^(?:(?:published(?: on)?|发布(?:于|时间)?|发布时间|日期|date|publicado el)[:：\s]*)?(\d{4}[-/年]\d{1,2}[-/月]\d{1,2}日?(?:[T ]\d{1,2}:\d{2}(?::\d{2})?(?:Z|[+-]\d\d:?\d\d)?)?|[a-z]{3,9} \d{1,2}, \d{4})(?:\s|·|$)`)
var relativeTime = regexp.MustCompile(`(?i)^(?:hace )?(\d{1,4})\s*(seconds?|minutes?|hours?|days?|minutos?|horas?|días?|秒钟?|分钟|小时|天)\s*(ago|前)?(?:\s|·|$)`)

var dateSeparators = strings.NewReplacer("年", "-", "月", "-", "日", "", "/", "-")

func (w window) parse(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if t, e := http.ParseTime(s); e == nil {
		return t
	}
	s = dateSeparators.Replace(s)
	for _, layout := range []string{time.RFC3339, time.RFC1123Z, time.RFC822Z, "2006-1-2T15:04:05-0700", "2006-1-2 15:04:05Z07:00", "2006-1-2 15:04:05", "2006-1-2 15:04", "2006-1-2", "Jan 2, 2006", "January 2, 2006"} {
		if t, e := time.ParseInLocation(layout, s, w.loc); e == nil {
			return t
		}
	}
	return time.Time{}
}
func (w window) infer(text string, snippet bool) time.Time {
	s := web.Clean(web.Clip(text, 160))
	if m := absolute.FindStringSubmatch(s); len(m) > 0 {
		return w.parse(m[1])
	}
	if !snippet {
		return time.Time{}
	}
	m := relativeTime.FindStringSubmatch(s)
	if len(m) == 0 || m[3] == "" && !strings.HasPrefix(strings.ToLower(s), "hace ") {
		return time.Time{}
	}
	n, _ := strconv.Atoi(m[1])
	unit := time.Second
	switch []rune(strings.ToLower(m[2]))[0] {
	case 'm', '分':
		unit = time.Minute
	case 'h', '小':
		unit = time.Hour
	case 'd', '天':
		unit = 24 * time.Hour
	}
	return w.now.Add(-time.Duration(n) * unit)
}
func (w window) annotate(c *candidate) {
	t := w.parse(c.Published)
	if t.IsZero() && c.Kind == "snippet" {
		t = w.infer(c.Evidence, true)
		if !t.IsZero() {
			c.DateSource = "snippet"
		}
	}
	if (t.IsZero() || c.DateSource == "snippet") && c.page.Text != "" {
		for _, line := range strings.SplitN(web.Clip(c.page.Text, 500), "\n", 7) {
			if len([]rune(line)) > 100 {
				continue
			}
			if inferred := w.infer(line, false); !inferred.IsZero() {
				t = inferred
				c.DateSource = "text"
				break
			}
		}
	}
	c.stamp = t
	if !t.IsZero() {
		c.Published = t.Format(time.RFC3339)
	}
}
func (w window) prioritize(list []candidate, final bool) {
	for i := range list {
		c := &list[i]
		w.annotate(c)
		t := c.stamp
		if !w.accepts(t) {
			if !t.IsZero() {
				c.Score *= .12
			}
			continue
		}
		if w.span == 0 {
			continue
		}
		if t.IsZero() || t.After(w.now.Add(5*time.Minute)) {
			c.Score *= .90
			continue
		}
		bonus := math.Exp(-max(0., float64(w.now.Sub(t))/float64(w.span)))
		weight := .35
		if !final {
			weight = .22
		}
		c.Score *= 1 - weight + 2*weight*bonus
	}
	if w.bounded() || w.span > 0 {
		sort.SliceStable(list, func(i, j int) bool { return list[i].Score > list[j].Score })
	}
}
