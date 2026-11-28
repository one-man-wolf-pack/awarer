//go:build windows

package fsx

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// OpenRemovableNoFollowAt is OpenNoFollowAt for a reader whose file another process
// may remove while the read is in progress: a lock token its writer releases, a run
// entry its owner rolls back or deletes.
//
// An ordinary Windows open does not share deletion, so while it is held the owner's
// unlink fails with a sharing violation, and an open that arrives while the owner's
// removal is in progress fails the same way. Sharing deletion lets the unlink proceed
// — the name disappears and this handle keeps reading the bytes it opened. An open
// that lands in the instant a removal is completing finds the file delete-pending;
// that is reported as ErrDeletePending, distinct from a file that refuses access.
//
// Nothing else about the open changes. The reparse point itself is opened, never
// followed, and a symlinked final component is refused on the opened handle, so no
// link is traversed between a check and the open. Sharing deletion permits another
// process's removal; it authorizes nothing here. It does not make an ordinary rename
// over this file succeed: MoveFileEx refuses to replace an open target whatever the
// reader shares. ReplaceReadBytesNoFollow is the one replacement that admits it.
func OpenRemovableNoFollowAt(root, rel string) (*os.File, error) {
	if err := checkRel(rel); err != nil {
		return nil, err
	}
	p := filepath.Join(root, filepath.FromSlash(rel))
	f, err := openRemovable(p)
	if err != nil && !errors.Is(err, ErrDeletePending) && hasNonDirectoryAncestorUnder(root, rel) {
		return nil, fmt.Errorf("%w: %s", ErrNotDirectory, p)
	}
	return f, err
}

func openRemovable(path string) (*os.File, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	name, err := windows.NewNTUnicodeString(ntPath(abs))
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	attrs := windows.OBJECT_ATTRIBUTES{ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	// The native call reports the NT status itself, which is what separates a removal
	// in progress from a refusal: the Win32 layer maps both to ERROR_ACCESS_DENIED.
	// FILE_OPEN_FOR_BACKUP_INTENT keeps os.Open's ability to open a directory, so a
	// caller that refuses a non-regular node sees the node and reports it as such.
	var h windows.Handle
	err = windows.NtCreateFile(&h, windows.GENERIC_READ|windows.SYNCHRONIZE, &attrs, &windows.IO_STATUS_BLOCK{}, nil,
		windows.FILE_ATTRIBUTE_NORMAL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN,
		windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_OPEN_REPARSE_POINT,
		0, 0)
	if err != nil {
		var status windows.NTStatus
		if errors.As(err, &status) {
			if status == windows.STATUS_DELETE_PENDING {
				return nil, &os.PathError{Op: "open", Path: path, Err: fmt.Errorf("%w: %w", ErrDeletePending, status.Errno())}
			}
			return nil, &os.PathError{Op: "open", Path: path, Err: status.Errno()}
		}
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(h), path)
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		_ = f.Close()
		return nil, &os.PathError{Op: "open", Path: path, Err: errSymlinkRejected}
	}
	return f, nil
}

// ntPath spells an absolute Win32 path in the NT namespace NtCreateFile resolves,
// which also has no legacy MAX_PATH limit.
func ntPath(abs string) string {
	switch {
	case strings.HasPrefix(abs, `\\?\`):
		return `\??\` + abs[len(`\\?\`):]
	case strings.HasPrefix(abs, `\\`):
		return `\??\UNC\` + abs[len(`\\`):]
	default:
		return `\??\` + abs
	}
}

// fileRenameInformationEx is the native FILE_RENAME_INFORMATION_EX header; the
// target name's UTF-16 code units follow it in the same buffer.
type fileRenameInformationEx struct {
	Flags          uint32
	RootDirectory  windows.Handle
	FileNameLength uint32
	FileName       [1]uint16
}

// fileRenameInformationExClass is FileRenameInformationEx, which x/sys/windows does
// not name.
const fileRenameInformationExClass = 65

// renameReplacingReaders renames oldName under dir to newName under newDir, replacing
// newName even while readers hold it open. MoveFileEx — os.Rename — refuses that
// replacement whatever the reader shares; a POSIX-semantics rename lets it proceed for
// a reader that shares deletion, as OpenRemovableNoFollowAt does. The reader keeps
// the bytes it opened, and the name moves to the new file in one step.
//
// Both names resolve relative to the held directory handles, not their paths, and
// the source is opened as the reparse point itself and refused if it is one, so the
// rename moves exactly the regular file named. There is no fallback: a filesystem
// that does not implement POSIX rename semantics, a refused access or a reader that
// does not share deletion is this rename's error, with its native status. Standard
// library os.Root.Rename is not used because it silently retries without those
// semantics and resolves from a re-opened path rather than the caller's handle.
func renameReplacingReaders(dir *os.File, oldName string, newDir *os.File, newName string) error {
	if err := checkLeafName(oldName); err != nil {
		return err
	}
	if err := checkLeafName(newName); err != nil {
		return err
	}
	linkErr := func(err error) error {
		return &os.LinkError{Op: "rename", Old: filepath.Join(dir.Name(), oldName), New: filepath.Join(newDir.Name(), newName), Err: err}
	}
	src, err := windows.NewNTUnicodeString(oldName)
	if err != nil {
		return linkErr(err)
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(dir.Fd()), ObjectName: src, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var h windows.Handle
	err = windows.NtCreateFile(&h, windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, &attrs, &windows.IO_STATUS_BLOCK{}, nil,
		windows.FILE_ATTRIBUTE_NORMAL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN,
		windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_NON_DIRECTORY_FILE,
		0, 0)
	if err != nil {
		return linkErr(nativeError(err))
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return linkErr(err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return linkErr(errSymlinkRejected)
	}

	name16, err := windows.UTF16FromString(newName)
	if err != nil {
		return linkErr(err)
	}
	name16 = name16[:len(name16)-1]
	head := unsafe.Offsetof(fileRenameInformationEx{}.FileName)
	size := head + uintptr(len(name16))*2
	// A uint64 backing array keeps the header's handle field aligned.
	buf := make([]uint64, (size+7)/8)
	ri := (*fileRenameInformationEx)(unsafe.Pointer(&buf[0]))
	ri.Flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	ri.RootDirectory = windows.Handle(newDir.Fd())
	ri.FileNameLength = uint32(len(name16) * 2)
	copy(unsafe.Slice(&ri.FileName[0], len(name16)), name16)
	err = windows.NtSetInformationFile(h, &windows.IO_STATUS_BLOCK{}, (*byte)(unsafe.Pointer(&buf[0])), uint32(size), fileRenameInformationExClass)
	if err != nil {
		return linkErr(nativeError(err))
	}
	return nil
}

// nativeError keeps an NT status's Win32 meaning, so errors.Is still recognizes
// ERROR_ACCESS_DENIED and the like, and appends the status itself, which the Win32
// mapping can blur.
func nativeError(err error) error {
	var status windows.NTStatus
	if errors.As(err, &status) {
		return fmt.Errorf("%w (NTSTATUS 0x%08X)", status.Errno(), uint32(status))
	}
	return err
}
