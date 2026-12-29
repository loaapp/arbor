package httpapi

// ValidAccess is a route declaration's check (New refuses a route whose
// declaration fails it), for the external tests.
func ValidAccess(a Access) error { return a.valid() }

// EffectfulGets is the GET routes held to the unsafe methods' same-origin
// rule, for the external tests.
func EffectfulGets() map[string]bool { return effectfulGets() }
