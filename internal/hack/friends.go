package hack

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"mcproxy/internal/fsutil"
	"mcproxy/internal/social"
)

var (
	friendsMu sync.RWMutex
	// Friends holds lowercase usernames skipped by targeting modules and highlighted by render modules.
	Friends = map[string]bool{}
)

// IsFriend reports whether name is in Friends, ignoring case and §-formatting (coloured names).
func IsFriend(name string) bool {
	key := strings.ToLower(strings.TrimSpace(social.StripFormatting(name)))
	if key == "" {
		return false
	}
	friendsMu.RLock()
	ok := Friends[key]
	friendsMu.RUnlock()
	return ok
}

// AddFriend adds name to the friend list (case-insensitive). Returns false if name is empty or already present.
func AddFriend(name string) bool {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return false
	}
	friendsMu.Lock()
	defer friendsMu.Unlock()
	if Friends == nil {
		Friends = map[string]bool{}
	}
	if Friends[key] {
		return false
	}
	Friends[key] = true
	return true
}

// RemoveFriend removes name from the friend list (case-insensitive). Returns false if not present.
func RemoveFriend(name string) bool {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return false
	}
	friendsMu.Lock()
	defer friendsMu.Unlock()
	if !Friends[key] {
		return false
	}
	delete(Friends, key)
	return true
}

// ListFriends returns all friend names sorted alphabetically.
func ListFriends() []string {
	friendsMu.RLock()
	defer friendsMu.RUnlock()
	out := make([]string, 0, len(Friends))
	for name, ok := range Friends {
		if ok {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

type friendsFile struct {
	Friends []string `json:"friends"`
}

// LoadFriends loads friends from a JSON file, replacing the in-memory set when the file exists.
// An unparseable file is moved to friends.json.bad; an error means it could not be moved and
// the caller must not save over it.
func LoadFriends(path string) error {
	var f friendsFile
	ok, err := fsutil.ReadJSON(path, &f)
	if err != nil || !ok {
		return err
	}
	next := make(map[string]bool, len(f.Friends))
	for _, name := range f.Friends {
		key := strings.ToLower(strings.TrimSpace(name))
		if key != "" {
			next[key] = true
		}
	}
	friendsMu.Lock()
	Friends = next
	friendsMu.Unlock()
	return nil
}

// SaveFriends atomically writes the current friend list to path as JSON.
func SaveFriends(path string) error {
	return fsutil.WriteJSONAtomic(path, friendsFile{Friends: ListFriends()}, 0o600)
}

// FriendsModule provides the `.friend` chat command and persists friends.json next to hack settings.
type FriendsModule struct {
	*Base
	path string
}

func init() { Register(func() Module { return NewFriendsModule() }) }

// NewFriendsModule returns a FriendsModule. Its `.friend` command works whether enabled or not.
func NewFriendsModule() *FriendsModule {
	return &FriendsModule{
		Base: NewBase("friends", "Friends", CatOther, "Keeps the friend list. Friends are never attacked. Add them under Players in Chat."),
	}
}

func (m *FriendsModule) setConfigDir(dir string) {
	if dir == "" {
		return
	}
	m.path = filepath.Join(dir, "friends.json")
	if err := LoadFriends(m.path); err != nil {
		slog.Warn("friends list unreadable; not saving friend changes this session", "err", err)
		m.path = "" // SaveFriends("") writes nothing
	}
}

func (m *FriendsModule) BackgroundService() {}

func (m *FriendsModule) Commands() []string { return []string{".friend"} }

func (m *FriendsModule) HandleCommand(ctx Ctx, _ *World, _ string, args []string) error {
	if len(args) == 0 {
		return ctx.Say("Friends: choose what to do with which player.")
	}
	switch strings.ToLower(args[0]) {
	case "add":
		name := strings.TrimSpace(strings.Join(args[1:], " "))
		if name == "" {
			return ctx.Say("Friends: which player?")
		}
		if !AddFriend(name) {
			return ctx.Say(fmt.Sprintf("%s is already a friend.", name))
		}
		if err := SaveFriends(m.path); err != nil {
			return ctx.Say(fmt.Sprintf("Added friend %s (save failed: %v)", name, err))
		}
		return ctx.Say(fmt.Sprintf("Added friend: %s", name))
	case "remove", "rm", "del":
		name := strings.TrimSpace(strings.Join(args[1:], " "))
		if name == "" {
			return ctx.Say("Friends: which player?")
		}
		if !RemoveFriend(name) {
			return ctx.Say(fmt.Sprintf("%s is not in your friends list.", name))
		}
		if err := SaveFriends(m.path); err != nil {
			return ctx.Say(fmt.Sprintf("Removed friend %s (save failed: %v)", name, err))
		}
		return ctx.Say(fmt.Sprintf("Removed friend: %s", name))
	case "list":
		list := ListFriends()
		if len(list) == 0 {
			return ctx.Say("Friends: (none)")
		}
		return ctx.Say(fmt.Sprintf("Friends (%d): %s", len(list), strings.Join(list, ", ")))
	default:
		return ctx.Say("Friends: choose what to do with which player.")
	}
}
