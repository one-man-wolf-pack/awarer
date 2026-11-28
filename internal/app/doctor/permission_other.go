//go:build !windows

package doctor

import "awarer/internal/domain/doctor"

// The supported Unix platforms check the owned layout paths' POSIX mode bits.
const platformPermissionCheck = doctor.PermissionPOSIXModeBits
