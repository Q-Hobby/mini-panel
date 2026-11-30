package cloudsync

import (
	"context"
	"fmt"
	"os"
	"sort"

	"mpn/internal/backup"
)

// Verified says whether the copy of one backup in the storage is complete: the folder holds MANIFEST and every file that the
// local backup has, each with the size of the local file. It only reads the listing, so it is cheap and can be asked again
// before anything is deleted. A storage that cannot be listed gives an error, and the answer is then "not verified".
func Verified(ctx context.Context, r Remote, siteName, stamp string, dirOf func(stamp string) string) (bool, error) {
	if !backup.ValidStamp(stamp) {
		return false, fmt.Errorf("invalid backup name %q", stamp)
	}
	names, err := filesOf(dirOf(stamp))
	if err != nil {
		return false, err
	}
	inside, err := r.List(ctx, siteName+"/"+stamp)
	if err != nil {
		return false, err
	}
	have := map[string]int64{}
	for _, e := range inside {
		if !e.Dir {
			have[e.Name] = e.Size
		}
	}
	for _, n := range names {
		fi, err := os.Stat(dirOf(stamp) + "/" + n)
		if err != nil {
			return false, err
		}
		size, ok := have[n]
		if !ok || size != fi.Size() {
			return false, nil
		}
	}
	return true, nil
}

// LocalExpired returns the local backups that may be deleted when only the newest `local` of them stay on the server. A backup
// beyond that number goes only if verified says its copy in the storage is complete, so the one copy that exists is never
// deleted. The newest `local` backups are never returned, and nothing is returned when local is not below the number kept.
func LocalExpired(complete []string, local, keep int, verified func(stamp string) bool) []string {
	if local < 0 || local >= keep {
		return nil
	}
	sorted := append([]string(nil), complete...)
	sort.Sort(sort.Reverse(sort.StringSlice(sorted)))
	if len(sorted) <= local {
		return nil
	}
	var out []string
	for _, stamp := range sorted[local:] {
		if verified(stamp) {
			out = append(out, stamp)
		}
	}
	sort.Strings(out)
	return out
}
