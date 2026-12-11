package metrics

// Reference is a published study an indicator borrows its rationale from.
// klaigo's indicators are proxies built from prompt timestamps; none of
// these studies validated them.
type Reference struct {
	Key      string
	Short    string // "Leroy, 2009"
	Citation string
	Finding  string // the finding the indicator relies on
}

var References = map[string]Reference{
	"leroy2009": {
		Key: "leroy2009", Short: "Leroy, 2009",
		Citation: "Leroy, S. (2009). Why is it so hard to do my work? The challenge of attention residue when switching between work tasks. Organizational Behavior and Human Decision Processes, 109(2), 168–181.",
		Finding:  "After switching away from an unfinished task, part of attention stays on it (attention residue) and performance on the next task drops.",
	},
	"cowan2001": {
		Key: "cowan2001", Short: "Cowan, 2001",
		Citation: "Cowan, N. (2001). The magical number 4 in short-term memory: A reconsideration of mental storage capacity. Behavioral and Brain Sciences, 24(1), 87–114.",
		Finding:  "Working memory holds about three to five chunks at once. klaigo uses this only as a rule of thumb for a sensible project limit.",
	},
	"masicampo2011": {
		Key: "masicampo2011", Short: "Masicampo & Baumeister, 2011",
		Citation: "Masicampo, E. J., & Baumeister, R. F. (2011). Consider it done! Plan making can eliminate the cognitive effects of unfulfilled goals. Journal of Personality and Social Psychology, 101(4), 667–683.",
		Finding:  "Unfulfilled goals keep intruding on thought; making a specific plan for them removes that intrusion without finishing them.",
	},
	"mark2008": {
		Key: "mark2008", Short: "Mark, Gudith & Klocke, 2008",
		Citation: "Mark, G., Gudith, D., & Klocke, U. (2008). The cost of interrupted work: More speed and stress. Proceedings of CHI 2008, 107–110.",
		Finding:  "People compensate for interruptions by working faster, at the price of more stress, frustration, time pressure and effort.",
	},
	"harvey2002": {
		Key: "harvey2002", Short: "Harvey, 2002",
		Citation: "Harvey, A. G. (2002). A cognitive model of insomnia. Behaviour Research and Therapy, 40(8), 869–893.",
		Finding:  "Worry and mental activity before sleep raise arousal and are a central maintaining factor of insomnia.",
	},
	"scullin2018": {
		Key: "scullin2018", Short: "Scullin et al., 2018",
		Citation: "Scullin, M. K., Krueger, M. L., Ballard, H. K., Pruett, N., & Bliwise, D. L. (2018). The effects of bedtime writing on difficulty falling asleep: A polysomnographic study comparing to-do lists and completed activity lists. Journal of Experimental Psychology: General, 147(1), 139–146.",
		Finding:  "In a sleep-lab study of 57 young adults, writing a to-do list for the coming days before bed led to falling asleep faster than writing about completed tasks. One small study; replication is not established.",
	},
	"phillips2017": {
		Key: "phillips2017", Short: "Phillips et al., 2017",
		Citation: "Phillips, A. J. K., Clerx, W. M., O'Brien, C. S., et al. (2017). Irregular sleep/wake patterns are associated with poorer academic performance and delayed circadian and sleep/wake timing. Scientific Reports, 7, 3216.",
		Finding:  "Students with irregular sleep timing had poorer grades and delayed circadian timing, independent of sleep duration.",
	},
	"windred2024": {
		Key: "windred2024", Short: "Windred et al., 2024",
		Citation: "Windred, D. P., Burns, A. C., Lane, J. M., et al. (2024). Sleep regularity is a stronger predictor of mortality risk than sleep duration: A prospective cohort study. Sleep, 47(1), zsad253.",
		Finding:  "In about 60,000 UK Biobank participants with accelerometers, sleep regularity predicted mortality more strongly than sleep duration.",
	},
	"wittmann2006": {
		Key: "wittmann2006", Short: "Wittmann et al., 2006",
		Citation: "Wittmann, M., Dinich, J., Merrow, M., & Roenneberg, T. (2006). Social jetlag: Misalignment of biological and social time. Chronobiology International, 23(1–2), 497–509.",
		Finding:  "The gap between weekday and weekend sleep timing (social jetlag) is associated with smoking, alcohol use and poorer well-being.",
	},
	"kivimaki2015": {
		Key: "kivimaki2015", Short: "Kivimäki et al., 2015",
		Citation: "Kivimäki, M., Jokela, M., Nyberg, S. T., et al. (2015). Long working hours and risk of coronary heart disease and stroke: A systematic review and meta-analysis. The Lancet, 386(10005), 1739–1746.",
		Finding:  "Working 55 hours a week or more was associated with a higher risk of stroke and, more weakly, coronary heart disease than 35–40 hours.",
	},
	"sonnentag2007": {
		Key: "sonnentag2007", Short: "Sonnentag & Fritz, 2007",
		Citation: "Sonnentag, S., & Fritz, C. (2007). The Recovery Experience Questionnaire: Development and validation of a measure for assessing recuperation and unwinding from work. Journal of Occupational Health Psychology, 12(3), 204–221.",
		Finding:  "Psychological detachment from work during off-job time is one of four recovery experiences, related to lower exhaustion and better well-being.",
	},
}

// RefOrder is the order references are listed on the method page.
var RefOrder = []string{"leroy2009", "cowan2001", "masicampo2011", "mark2008", "harvey2002", "scullin2018",
	"phillips2017", "windred2024", "wittmann2006", "kivimaki2015", "sonnentag2007"}

// Method describes one indicator for the method page.
type Method struct {
	Title     string
	Measures  string
	OK        string
	Stretched string
	High      string
	Refs      []string
}

var Methods = []Method{
	{"Estimated cognitive load", "Sum of project weights. Each project counts up to 1: halving every 7 idle days since you last typed in it (adjustable), less for one-off visits, less when its repository is clean and pushed, a quarter when parked, nothing when killed or finished.",
		"at or below your declared limit", "up to 1.5 × your limit", "above 1.5 × your limit", []string{"leroy2009", "cowan2001", "masicampo2011"}},
	{"Nights past bedtime", "Evenings in the last 7 with at least one prompt you typed after your declared bedtime.",
		"0–1", "2–3", "4 or more", []string{"harvey2002", "windred2024"}},
	{"Wind-down buffer", "Median time between your last typed prompt of the evening and bedtime, over evenings with prompts in the last 14 days.",
		"an hour or more", "0–59 minutes", "past bedtime", []string{"harvey2002", "scullin2018"}},
	{"Stop-time regularity", "Standard deviation of the time of your last typed prompt, over evenings with prompts in the last 28 days. A proxy for the regularity of your evening, not of your sleep.",
		"±45 min or less", "±46–90 min", "more than ±90 min", []string{"phillips2017", "windred2024", "wittmann2006"}},
	{"Context switching", "Average number of times a day your typed prompts moved to a different project, on active days of the last 14.",
		"4 or fewer", "5–10", "more than 10", []string{"leroy2009", "mark2008"}},
	{"Hands-on hours", "Bursts of typed prompts across all agents over the last 7 days; prompts less than 30 minutes apart join a burst, and each burst gets 10 extra minutes. Time the agents work without you is not counted.",
		"45 h or less", "46–55 h", "more than 55 h", []string{"kivimaki2015"}},
	{"Recovery days", "Days in the last 14 without a single prompt you typed, in any agent.",
		"4 or more", "2–3", "0–1", []string{"sonnentag2007"}},
	{"Open loops", "Active projects idle for more than 14 days without a park or kill decision, plus open first steps and decisions from your dumps.",
		"2 or fewer", "3–5", "more than 5", []string{"masicampo2011"}},
}
