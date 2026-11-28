package doctor

import "awarer/internal/domain/doctor"

// Windows ACLs are not inspected: the mode bits Go synthesizes there say nothing
// about who can read local evidence.
const platformPermissionCheck = doctor.PermissionWindowsACLUnassessed
