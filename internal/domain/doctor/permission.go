package doctor

// PermissionCheck names the method doctor used for its owned-state permission
// check. It is a platform capability fact reported beside the findings, never a
// finding or a pass: neither token certifies that local evidence is private.
type PermissionCheck string

const (
	// PermissionPOSIXModeBits: the bounded check of the awa-owned layout paths' POSIX
	// mode bits ran. A broad mode is still reported as an ordinary finding; this is
	// not an ACL audit and not a successful result.
	PermissionPOSIXModeBits PermissionCheck = "posix-mode-bits"
	// PermissionWindowsACLUnassessed: no permission inspection was performed. The
	// mode bits Go synthesizes on Windows cannot establish exposure or privacy under
	// an ACL, so doctor makes no claim either way.
	PermissionWindowsACLUnassessed PermissionCheck = "windows-acl-unassessed"
)

var permissionChecks = []PermissionCheck{PermissionPOSIXModeBits, PermissionWindowsACLUnassessed}

// PermissionChecks returns the closed permission-check vocabulary.
func PermissionChecks() []PermissionCheck {
	return append([]PermissionCheck(nil), permissionChecks...)
}

// Assessed reports whether the method inspects permissions at all, so whether the
// check can contribute a pass or a finding.
func (p PermissionCheck) Assessed() bool { return p == PermissionPOSIXModeBits }
