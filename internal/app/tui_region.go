package app

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

const regionFieldLabel = "Relay region"

// uiRegionsLoaded carries the relay list to the form that requested it.
type uiRegionsLoaded struct {
	form   *uiForm
	labels []string
	err    error
}

func regionField(current string) uiField {
	f := selectField("region", regionFieldLabel+" (loading list…)", current, nil, false, true)
	f.choices = regionChoices(current, nil)
	if current == "" {
		f.input.SetValue(autoRegion)
	}
	return f
}

// regionSpec drops the code and name that follow the ID in a region label.
func regionSpec(label string) string {
	spec, _, _ := strings.Cut(label, " ")
	return spec
}

// regionChoices keeps a current relay that is missing from the list selectable.
func regionChoices(current string, labels []string) []string {
	choices := append([]string{autoRegion}, labels...)
	if spec := regionSpec(current); spec != "" && matchRegion(choices, spec) == "" {
		choices = append(choices, current)
	}
	return choices
}

func matchRegion(choices []string, spec string) string {
	for _, choice := range choices {
		if regionSpec(choice) == spec {
			return choice
		}
	}
	return ""
}

func (f *uiForm) regionIndex() int {
	for i := range f.fields {
		if f.fields[i].name == "region" {
			return i
		}
	}
	return -1
}

func (f *uiForm) regionVisible() bool {
	return f.operation == "key.set-region" ||
		f.value("role") == "server" && (f.operation != "key.create" || f.value("type") == "generate")
}

func (f *uiForm) addRegion(args *[]string) {
	if f.regionVisible() {
		*args = append(*args, "--region="+regionSpec(f.value("region")))
	}
}

// selectRegion shows the relay saved in a newly chosen key.
func (f *uiForm) selectRegion(spec string) {
	i := f.regionIndex()
	if i < 0 || spec == "" {
		return
	}
	field := &f.fields[i]
	field.choices = regionChoices(spec, field.regionLabels)
	field.input.SetValue(matchRegion(field.choices, spec))
}

func (f *uiForm) loadRegions() tea.Cmd {
	if f.regionIndex() < 0 {
		return nil
	}
	return func() tea.Msg {
		labels, err := RegionLabels()
		return uiRegionsLoaded{form: f, labels: labels, err: err}
	}
}

func (f *uiForm) regionsLoaded(msg uiRegionsLoaded) {
	i := f.regionIndex()
	if msg.form != f || i < 0 {
		return
	}
	field := &f.fields[i]
	if msg.err != nil {
		field.label = regionFieldLabel + " (list unavailable; reopen to retry)"
		return
	}
	field.label = regionFieldLabel
	field.regionLabels = msg.labels
	highlighted := ""
	open := f.choice != nil && f.choice.field == i
	if open {
		if items := f.choiceItems(); f.choice.cursor < len(items) {
			highlighted = regionSpec(items[f.choice.cursor])
		}
	}
	f.selectRegion(regionSpec(field.input.Value()))
	if open {
		// Keep the highlighted relay under the cursor while the list grows.
		f.choice.selected = map[string]bool{field.input.Value(): true}
		f.choice.cursor = 0
		for n, item := range f.choiceItems() {
			if regionSpec(item) == highlighted {
				f.choice.cursor = n
			}
		}
	}
}
