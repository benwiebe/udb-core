package launch

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"slices"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

type Identity struct {
	UID, GID   uint32
	Groups     []uint32
	User, Home string
}

func RuntimeIdentity(runAs string) (Identity, error) {
	if uid := os.Geteuid(); uid != 0 {
		if runAs != "" {
			return Identity{}, errors.New("--run-as requires a root launcher")
		}
		groups, err := os.Getgroups()
		if err != nil {
			return Identity{}, err
		}
		id := Identity{UID: uint32(uid), GID: uint32(os.Getegid())}
		for _, gid := range groups {
			id.Groups = append(id.Groups, uint32(gid))
		}
		return id, nil
	}
	if runAs != "" {
		account, err := user.Lookup(runAs)
		if err != nil {
			return Identity{}, fmt.Errorf("lookup runtime account: %w", err)
		}
		return accountIdentity(account, "")
	}
	sudoUID, sudoGID := os.Getenv("SUDO_UID"), os.Getenv("SUDO_GID")
	uid, err := number(sudoUID)
	if err != nil || uid == 0 || sudoGID == "" {
		return Identity{}, errors.New("root launch requires --run-as USER or sudo from a non-root account")
	}
	account, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err != nil {
		return Identity{}, fmt.Errorf("lookup invoking account: %w", err)
	}
	return accountIdentity(account, sudoGID)
}

func accountIdentity(account *user.User, groupOverride string) (Identity, error) {
	uid, err := number(account.Uid)
	if err != nil || uid == 0 {
		return Identity{}, errors.New("runtime account must have a non-root numeric UID")
	}
	primary, err := number(account.Gid)
	if err != nil {
		return Identity{}, err
	}
	id := Identity{UID: uid, GID: primary, User: account.Username, Home: account.HomeDir}
	groups, err := account.GroupIds()
	if err != nil {
		return Identity{}, fmt.Errorf("read groups for %q: %w", id.User, err)
	}
	id.Groups = append(id.Groups, primary)
	for _, value := range groups {
		gid, err := number(value)
		if err != nil {
			return Identity{}, err
		}
		if !slices.Contains(id.Groups, gid) {
			id.Groups = append(id.Groups, gid)
		}
	}
	if groupOverride != "" {
		gid, err := number(groupOverride)
		if err != nil || !slices.Contains(id.Groups, gid) {
			return Identity{}, errors.New("SUDO_GID must identify a group of the invoking user")
		}
		id.GID = gid
	}
	return id, nil
}

func number(value string) (uint32, error) {
	id, err := strconv.ParseUint(value, 10, 32)
	if err != nil || id == uint64(^uint32(0)) {
		return 0, fmt.Errorf("invalid user or group ID %q", value)
	}
	return uint32(id), nil
}

func (id Identity) Credential() *syscall.Credential {
	if os.Geteuid() != 0 {
		return nil
	}
	return &syscall.Credential{Uid: id.UID, Gid: id.GID, Groups: id.Groups}
}

func (id Identity) Drop() error {
	if id.UID == 0 {
		return errors.New("refusing to retain root privileges")
	}
	// Use syscall's process-wide operations, which use libc in cgo builds.
	// A raw Linux system call would change only the calling thread.
	if os.Geteuid() == 0 {
		groups := make([]int, len(id.Groups))
		for i, group := range id.Groups {
			groups[i] = int(group)
		}
		if err := syscall.Setgroups(groups); err != nil {
			return fmt.Errorf("set supplementary groups: %w", err)
		}
		if err := syscall.Setresgid(int(id.GID), int(id.GID), int(id.GID)); err != nil {
			return fmt.Errorf("drop group privileges: %w", err)
		}
		if err := syscall.Setresuid(int(id.UID), int(id.UID), int(id.UID)); err != nil {
			return fmt.Errorf("drop user privileges: %w", err)
		}
	}
	uid, euid, savedUID := unix.Getresuid()
	gid, egid, savedGID := unix.Getresgid()
	if uint32(uid) != id.UID || uid != euid || uid != savedUID ||
		uint32(gid) != id.GID || gid != egid || gid != savedGID {
		return errors.New("could not verify unprivileged runtime identity")
	}
	actual, err := os.Getgroups()
	if err != nil {
		return err
	}
	expected := make([]int, len(id.Groups))
	for i, group := range id.Groups {
		expected[i] = int(group)
	}
	slices.Sort(actual)
	slices.Sort(expected)
	if !slices.Equal(actual, expected) {
		return errors.New("could not verify runtime supplementary groups")
	}
	return nil
}
