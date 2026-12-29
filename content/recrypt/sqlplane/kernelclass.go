package sqlplane

import "strings"

// The classes the kernel's codec seals under (content/kernel's own
// constants: a sealed text opens only under the class it was sealed with).
const (
	classBody       = "kernel.body"
	classState      = "kernel.state"
	classProjection = "kernel.projection"
	classParams     = "kernel.params"
	classNote       = "kernel.note"
	className       = "kernel.name"
	classSuccessor  = "kernel.successor"
	classExport     = "kernel.export"
	// the sealed texts beside the digest forms of a flagged control field (content/kernel/pii.go)
	classPIIExternal = "kernel.pii.external_id"
	classPIILabel    = "kernel.pii.label"
	classPIIInstance = "kernel.pii.instance_key"
)

// bodyClass is the class of a sealed text in a payload's stored form: the
// payload sealed whole (path ""), or beside its clear head ("$enc"), a
// successor's params sealed where they stand, a participant's name; a
// bounce (an undeliverable message) carries the payload it bounced under
// "payload".
func bodyClass(path string) string {
	path = strings.TrimPrefix(path, "payload.")
	switch path {
	case "", "payload", "$enc":
		return classBody
	case "successor.params":
		return classSuccessor
	case "name":
		return className
	}
	return ""
}
