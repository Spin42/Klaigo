package web

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"strings"
	"time"

	"github.com/spin42/klaigo/internal/metrics"
)

// Charts are inline SVG drawn on the server. Colors come from CSS custom
// properties (see assets/input.css) so light and dark mode each get their
// own validated steps. Every mark carries a data-tip read by the shared
// tooltip script, on a hit target larger than the mark.

const (
	cw = 640.0 // viewBox width
)

type svgBuf struct{ strings.Builder }

func (b *svgBuf) f(format string, a ...any) { fmt.Fprintf(&b.Builder, format, a...) }

func tip(s string) string { return html.EscapeString(s) }

func open(b *svgBuf, h float64, label string) { openW(b, cw, h, label) }

func openW(b *svgBuf, w, h float64, label string) {
	b.f(`<svg viewBox="0 0 %.0f %.0f" class="w-full h-auto overflow-visible" role="img" aria-label="%s">`, w, h, tip(label))
}

// Sparkline is a small 2px line with the last point marked.
func Sparkline(vals []float64, ref float64) template.HTML {
	if len(vals) < 2 {
		return ""
	}
	const w, h, pad = 120.0, 32.0, 3.0
	lo, hi := minmax(vals)
	if ref > 0 {
		lo, hi = math.Min(lo, ref), math.Max(hi, ref)
	}
	if hi == lo {
		hi = lo + 1
	}
	x := func(i int) float64 { return pad + float64(i)*(w-2*pad)/float64(len(vals)-1) }
	y := func(v float64) float64 { return h - pad - (v-lo)/(hi-lo)*(h-2*pad) }
	var b svgBuf
	b.f(`<svg viewBox="0 0 %.0f %.0f" class="h-8 w-full" aria-hidden="true">`, w, h)
	if ref > 0 {
		b.f(`<line x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f" stroke="var(--axis)" stroke-dasharray="3 3" stroke-width="1"/>`, pad, w-pad, y(ref), y(ref))
	}
	var pts []string
	for i, v := range vals {
		pts = append(pts, fmt.Sprintf("%.1f,%.1f", x(i), y(v)))
	}
	b.f(`<polyline points="%s" fill="none" stroke="var(--series-1)" stroke-width="2" stroke-linejoin="round" stroke-linecap="round"/>`, strings.Join(pts, " "))
	b.f(`<circle cx="%.1f" cy="%.1f" r="3" fill="var(--series-1)" stroke="var(--surface)" stroke-width="2"/>`, x(len(vals)-1), y(vals[len(vals)-1]))
	b.f(`</svg>`)
	return template.HTML(b.String())
}

// LoadChart shows the estimated load per day with the declared limit.
func LoadChart(pts []metrics.LoadPoint, limit float64) template.HTML {
	if len(pts) < 2 {
		return ""
	}
	const h, l, r, t, bt = 220.0, 34.0, 12.0, 14.0, 26.0
	vals := make([]float64, len(pts))
	for i, p := range pts {
		vals[i] = p.Load
	}
	_, hi := minmax(vals)
	top := niceCeil(math.Max(hi, limit) * 1.15)
	pw, ph := cw-l-r, h-t-bt
	x := func(i int) float64 { return l + float64(i)*pw/float64(len(pts)-1) }
	y := func(v float64) float64 { return t + ph - v/top*ph }
	var b svgBuf
	open(&b, h, "Estimated cognitive load per day, last 28 days")
	for _, v := range ticks(top, 4) {
		b.f(`<line x1="%.0f" x2="%.0f" y1="%.1f" y2="%.1f" stroke="var(--grid)" stroke-width="1"/>`, l, cw-r, y(v), y(v))
		b.f(`<text x="%.0f" y="%.1f" class="tick" text-anchor="end" dominant-baseline="middle">%s</text>`, l-8, y(v), trimFloat(v))
	}
	var line, area []string
	for i, v := range vals {
		line = append(line, fmt.Sprintf("%.1f,%.1f", x(i), y(v)))
	}
	area = append(area, fmt.Sprintf("%.1f,%.1f", x(0), y(0)))
	area = append(area, line...)
	area = append(area, fmt.Sprintf("%.1f,%.1f", x(len(vals)-1), y(0)))
	b.f(`<polygon points="%s" fill="var(--series-1)" fill-opacity="0.12"/>`, strings.Join(area, " "))
	b.f(`<polyline points="%s" fill="none" stroke="var(--series-1)" stroke-width="2" stroke-linejoin="round" stroke-linecap="round"/>`, strings.Join(line, " "))
	// Declared limit.
	b.f(`<line x1="%.0f" x2="%.0f" y1="%.1f" y2="%.1f" stroke="var(--ink-2)" stroke-dasharray="5 4" stroke-width="1.5"/>`, l, cw-r, y(limit), y(limit))
	b.f(`<text x="%.0f" y="%.1f" class="tick" text-anchor="end">your limit %s</text>`, cw-r, y(limit)-6, trimFloat(limit))
	// Axis and date ticks every 7 days, ending on today.
	b.f(`<line x1="%.0f" x2="%.0f" y1="%.1f" y2="%.1f" stroke="var(--axis)" stroke-width="1"/>`, l, cw-r, y(0), y(0))
	for i := len(pts) - 1; i >= 0; i -= 7 {
		b.f(`<text x="%.1f" y="%.0f" class="tick" text-anchor="middle">%s</text>`, x(i), h-6, pts[i].Day.Format("2 Jan"))
	}
	last := len(vals) - 1
	b.f(`<circle cx="%.1f" cy="%.1f" r="4.5" fill="var(--series-1)" stroke="var(--surface)" stroke-width="2"/>`, x(last), y(vals[last]))
	b.f(`<text x="%.1f" y="%.1f" class="label" text-anchor="end">%.1f</text>`, x(last)-8, y(vals[last])-8, vals[last])
	// Hover: one column per day, a crosshair dot shown on hover.
	step := pw / float64(len(pts)-1)
	for i, p := range pts {
		b.f(`<g class="hit" data-tip="%s"><rect x="%.1f" y="%.0f" width="%.1f" height="%.0f" fill="transparent"/>`,
			tip(fmt.Sprintf("%s · %.1f projects", p.Day.Format("Mon 2 Jan"), p.Load)), x(i)-step/2, t, step, ph)
		b.f(`<line class="xh" x1="%.1f" x2="%.1f" y1="%.0f" y2="%.1f" stroke="var(--axis)" stroke-width="1"/>`, x(i), x(i), t, y(0))
		b.f(`<circle class="xh" cx="%.1f" cy="%.1f" r="4" fill="var(--series-1)" stroke="var(--surface)" stroke-width="2"/></g>`, x(i), y(p.Load))
	}
	b.f(`</svg>`)
	return template.HTML(b.String())
}

// StopChart shows, per night, when the last typed prompt came and where
// bedtime was. Later is lower, like going deeper into the night.
func StopChart(ns []metrics.NightPoint) template.HTML {
	if len(ns) == 0 {
		return ""
	}
	const h, l, r, t, bt = 240.0, 44.0, 12.0, 12.0, 26.0
	const startH, spanH = 18.0, 10.0 // 18:00 to 04:00
	pw, ph := cw-l-r, h-t-bt
	col := pw / float64(len(ns))
	x := func(i int) float64 { return l + col*(float64(i)+0.5) }
	y := func(n metrics.NightPoint, at time.Time) float64 {
		hrs := at.Sub(n.Night.Evening).Hours() - startH
		hrs = math.Max(0, math.Min(spanH, hrs))
		return t + hrs/spanH*ph
	}
	var b svgBuf
	open(&b, h, "Time of the last typed prompt per night, against bedtime")
	for i := 0; i <= 10; i += 2 {
		yy := t + float64(i)/spanH*ph
		b.f(`<line x1="%.0f" x2="%.0f" y1="%.1f" y2="%.1f" stroke="var(--grid)" stroke-width="1"/>`, l, cw-r, yy, yy)
		b.f(`<text x="%.0f" y="%.1f" class="tick" text-anchor="end" dominant-baseline="middle">%02d:00</text>`, l-8, yy, (18+i)%24)
	}
	for i, n := range ns {
		bx := x(i)
		by := y(n, n.Night.Bedtime)
		b.f(`<line x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f" stroke="var(--ink-2)" stroke-width="2" stroke-linecap="round"/>`, bx-col*0.38, bx+col*0.38, by, by)
		if n.Night.Evening.Weekday() == time.Monday {
			b.f(`<text x="%.1f" y="%.0f" class="tick" text-anchor="middle">%s</text>`, bx, h-6, n.Night.Evening.Format("2 Jan"))
		}
		label := n.Night.Evening.Format("Mon 2 Jan") + " · bedtime " + n.Night.Bedtime.Format("15:04")
		if n.Prompts > 0 {
			py := y(n, n.Last)
			if n.Overrun {
				// Past bedtime: a filled diamond in the serious step, plus a stem from bedtime.
				b.f(`<line x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f" stroke="var(--serious)" stroke-width="2"/>`, bx, bx, by, py)
				b.f(`<path d="M%.1f %.1f l5 5 l-5 5 l-5 -5 z" fill="var(--serious)" stroke="var(--surface)" stroke-width="1.5"/>`, bx, py-5)
				label += fmt.Sprintf(" · last prompt %s · %d after bedtime", n.Last.Format("15:04"), n.Late)
			} else {
				b.f(`<circle cx="%.1f" cy="%.1f" r="4.5" fill="var(--series-1)" stroke="var(--surface)" stroke-width="2"/>`, bx, py)
				label += " · last prompt " + n.Last.Format("15:04")
			}
		} else {
			label += " · no evening prompts"
		}
		if n.Dumped {
			label += " · dump done"
		}
		b.f(`<rect class="hit" data-tip="%s" x="%.1f" y="%.0f" width="%.1f" height="%.0f" fill="transparent"/>`, tip(label), bx-col/2, t, col, ph)
	}
	b.f(`</svg>`)
	return template.HTML(b.String())
}

// Heatmap shows typed prompts by evening weekday and half hour.
func Heatmap(hm metrics.Heatmap) template.HTML {
	const l, t, bt = 44.0, 6.0, 24.0
	rowH, gap := 26.0, 2.0
	h := t + 7*rowH + bt
	cellW := (cw - l - 8) / metrics.HeatCols
	names := []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}
	plural := []string{"Mondays", "Tuesdays", "Wednesdays", "Thursdays", "Fridays", "Saturdays", "Sundays"}
	var b svgBuf
	open(&b, h, "Typed prompts by evening and half hour, last 8 weeks")
	for r := 0; r < 7; r++ {
		yy := t + float64(r)*rowH
		b.f(`<text x="%.0f" y="%.1f" class="tick" text-anchor="end" dominant-baseline="middle">%s</text>`, l-8, yy+rowH/2, names[r])
		for c := 0; c < metrics.HeatCols; c++ {
			v := hm.Cells[r][c]
			xx := l + float64(c)*cellW
			from := clock(18*60 + c*30)
			to := clock(18*60 + c*30 + 30)
			b.f(`<rect class="hit cell" data-tip="%s" x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="3" fill="%s"/>`,
				tip(fmt.Sprintf("%s %s–%s · %d prompts", plural[r], from, to, v)), xx+gap/2, yy+gap/2, cellW-gap, rowH-gap, seq(v, hm.Max))
		}
		if bc := hm.Bedtime[r]; bc >= 0 && bc <= metrics.HeatCols {
			bx := l + float64(bc)*cellW
			b.f(`<line x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f" stroke="var(--ink-1)" stroke-width="2" stroke-linecap="round"/>`, bx, bx, yy+3, yy+rowH-3)
		}
	}
	for c := 0; c <= metrics.HeatCols; c += 4 {
		b.f(`<text x="%.1f" y="%.0f" class="tick" text-anchor="middle">%s</text>`, l+float64(c)*cellW, h-6, clock(18*60+c*30))
	}
	b.f(`</svg>`)
	return template.HTML(b.String())
}

// seq maps a count to the sequential blue ramp; zero recedes to the grid.
func seq(v, maxV int) string {
	if v == 0 || maxV == 0 {
		return "var(--cell-0)"
	}
	steps := []string{"var(--seq-1)", "var(--seq-2)", "var(--seq-3)", "var(--seq-4)", "var(--seq-5)"}
	i := int(math.Ceil(float64(v)/float64(maxV)*float64(len(steps)))) - 1
	return steps[max(0, min(i, len(steps)-1))]
}

// Bars draws one series of vertical bars with an optional reference line.
func Bars(labels []string, tips []string, vals []float64, ref float64, refLabel, aria string) template.HTML {
	return bars(cw, labels, tips, vals, ref, refLabel, aria)
}

// bars draws on a canvas w units wide; a wider canvas keeps the text at the
// same size when the chart spans a wider card.
func bars(w float64, labels []string, tips []string, vals []float64, ref float64, refLabel, aria string) template.HTML {
	if len(vals) == 0 {
		return ""
	}
	const h, l, r, t, bt = 200.0, 34.0, 12.0, 14.0, 26.0
	_, hi := minmax(vals)
	top := niceCeil(math.Max(hi, ref) * 1.1)
	if top == 0 {
		top = 1
	}
	pw, ph := w-l-r, h-t-bt
	col := pw / float64(len(vals))
	bw := math.Min(col*0.62, 36)
	y := func(v float64) float64 { return t + ph - v/top*ph }
	var b svgBuf
	openW(&b, w, h, aria)
	for _, v := range ticks(top, 4) {
		b.f(`<line x1="%.0f" x2="%.0f" y1="%.1f" y2="%.1f" stroke="var(--grid)" stroke-width="1"/>`, l, w-r, y(v), y(v))
		b.f(`<text x="%.0f" y="%.1f" class="tick" text-anchor="end" dominant-baseline="middle">%s</text>`, l-8, y(v), trimFloat(v))
	}
	for i, v := range vals {
		cx := l + col*(float64(i)+0.5)
		if v > 0 {
			hh := y(0) - y(v)
			rr := math.Min(4, hh/2)
			// Rounded data end, square at the baseline.
			b.f(`<path d="M%.1f %.1f v%.1f a%.1f %.1f 0 0 1 %.1f %.1f h%.1f a%.1f %.1f 0 0 1 %.1f %.1f v%.1f z" fill="var(--series-1)"/>`,
				cx-bw/2, y(0), -(hh - rr), rr, rr, rr, -rr, bw-2*rr, rr, rr, rr, rr, hh-rr)
		}
		b.f(`<rect class="hit" data-tip="%s" x="%.1f" y="%.0f" width="%.1f" height="%.0f" fill="transparent"/>`, tip(tips[i]), cx-col/2, t, col, ph)
		if labels[i] != "" {
			b.f(`<text x="%.1f" y="%.0f" class="tick" text-anchor="middle">%s</text>`, cx, h-6, labels[i])
		}
	}
	b.f(`<line x1="%.0f" x2="%.0f" y1="%.1f" y2="%.1f" stroke="var(--axis)" stroke-width="1"/>`, l, w-r, y(0), y(0))
	if ref > 0 {
		b.f(`<line x1="%.0f" x2="%.0f" y1="%.1f" y2="%.1f" stroke="var(--ink-2)" stroke-dasharray="5 4" stroke-width="1.5"/>`, l, w-r, y(ref), y(ref))
		b.f(`<text x="%.0f" y="%.1f" class="tick" text-anchor="end">%s</text>`, w-r, y(ref)-6, tip(refLabel))
	}
	b.f(`</svg>`)
	return template.HTML(b.String())
}

func WeekBars(ws []metrics.WeekPoint) template.HTML {
	var labels, tips []string
	var vals []float64
	for _, w := range ws {
		labels = append(labels, w.Start.Format("2 Jan"))
		tips = append(tips, fmt.Sprintf("Week of %s · %.0f h hands-on · %d nights past bedtime", w.Start.Format("2 Jan"), w.Hours, w.LateNights))
		vals = append(vals, w.Hours)
	}
	return Bars(labels, tips, vals, 55, "55 h", "Estimated hands-on hours per week, last 8 weeks")
}

func DayBars(ds []metrics.DayPoint) template.HTML {
	var labels, tips []string
	var vals []float64
	for _, d := range ds {
		lab := d.Day.Format("Mon 2")
		labels = append(labels, lab)
		tips = append(tips, fmt.Sprintf("%s · %d switches between %d projects · %d prompts · %.1f h", d.Day.Format("Mon 2 Jan"), d.Switches, d.Projects, d.Prompts, d.Hours))
		vals = append(vals, float64(d.Switches))
	}
	// Drawn for a full-width card.
	return bars(2*cw, labels, tips, vals, 0, "", "Project switches per day, last 14 days")
}

func minmax(v []float64) (float64, float64) {
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, x := range v {
		lo, hi = math.Min(lo, x), math.Max(hi, x)
	}
	return lo, hi
}

func niceCeil(v float64) float64 {
	if v <= 0 {
		return 1
	}
	p := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if v <= m*p {
			return m * p
		}
	}
	return 10 * p
}

func ticks(top float64, n int) []float64 {
	var out []float64
	for i := 0; i <= n; i++ {
		out = append(out, top*float64(i)/float64(n))
	}
	return out
}

func trimFloat(v float64) string {
	if v == math.Trunc(v) {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.1f", v)
}

func clock(min int) string {
	min %= 24 * 60
	return fmt.Sprintf("%02d:%02d", min/60, min%60)
}
