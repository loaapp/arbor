package boundaries_test

import "github.com/loaapp/arbor/directory"

// the directory's rows (§14, C9): an identity's display name and attributes are
// personal data, sealed under the environment's scope; the subject, audience,
// dates and generation are the sign-in's keys and stay clear
func init() {
	rowStructs = append(rowStructs, directory.ManagedIdentity{}, directory.Invite{})
}
