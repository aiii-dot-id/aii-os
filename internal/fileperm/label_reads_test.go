package fileperm

import "testing"

func TestOnlyALabelWithNoReadUpAtMediumOrAboveDeniesALowRead(t *testing.T) {
	for sddl, want := range map[string]bool{
		"S:(ML;OICI;NWNR;;;ME)":   true,
		"S:(ML;;NWNR;;;ME)":       true,
		"S:(ML;ID;NWNR;;;ME)":     true,
		"S:(ML;OICIID;NWNR;;;ME)": true,
		"S:(ML;;NRNW;;;HI)":       true,
		"S:(ML;;NR;;;SI)":         true,
		"":                        false,
		"S:":                      false,
		"S:(ML;OICI;NW;;;ME)":     false,
		"S:(ML;OICI;NW;;;LW)":     false,
		"S:(ML;OICIID;NWNR;;;LW)": false,
		"S:(ML;OICIIO;NWNR;;;ME)": false,
		"S:(ML;CIOI;NWNR;;;ME)":   true,
		"S:(ML;;NXNW;;;ME)":       false,
		"S:(AU;SA;FA;;;WD)":       false,
		"S:(ML;OICI;NWNR;;;ME":    false,
		"D:(A;;FA;;;WD)":          false,
	} {
		if got := DeniesLowRead(sddl); got != want {
			t.Errorf("DeniesLowRead(%q) = %v, want %v", sddl, got, want)
		}
	}
}
