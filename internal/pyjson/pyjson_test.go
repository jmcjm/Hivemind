package pyjson

import "testing"

// PyStr prints a member as Python's str() does: letters and meta.json hold values of any type.
func TestPyStr(t *testing.T) {
	v, err := Decode([]byte(`{"t": true, "f": false, "z": null, "neg": -0.0, "big": 123456789012345678901, "e": 1e3, "l": [1, false, "a"]}`))
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"t": "True", "f": "False", "z": "None", "neg": "-0.0", "big": "123456789012345678901", "e": "1000.0"} {
		if m, _ := v.Get(k); m.PyStr() != want {
			t.Errorf("%s: %q, want %q", k, m.PyStr(), want)
		}
	}
}
