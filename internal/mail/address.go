package mail

import "strings"

// Address is a recipient of `hive send`: coord, a drone, all, or one of those in another front
// written <front>:<name>.
type Address struct {
	// Front is the front named before the first colon; Explicit tells "" from no front at all.
	Front    string
	Explicit bool
	Name     string
}

// ParseAddress splits t at its first colon: "wms:coord" is coord of front wms, "wms:a:b" drone
// "a:b" of front wms, "kafka" a bare name.
func ParseAddress(t string) Address {
	if front, name, ok := strings.Cut(t, ":"); ok {
		return Address{Front: front, Explicit: true, Name: name}
	}
	return Address{Name: t}
}

// String is the address as written.
func (a Address) String() string {
	if a.Explicit {
		return a.Front + ":" + a.Name
	}
	return a.Name
}
