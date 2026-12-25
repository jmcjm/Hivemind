package brief

import "testing"

func TestContextLimit(t *testing.T) {
	for line, want := range map[string]string{
		"": "", "Context: large": "off", "Context: Off": "off", "Context: 900k": "900000", "Context: 750000": "750000",
		"Context: 0k": "refused", "Context: the queue is slow": "", "Context: 99999999999999999999": "refused",
	} {
		got, _, ok := ContextLimit([]byte("# Job\n" + line + "\nDo it.\n"))
		if !ok {
			got = "refused"
		}
		if got != want {
			t.Errorf("%q: %q, want %q", line, got, want)
		}
	}
}
