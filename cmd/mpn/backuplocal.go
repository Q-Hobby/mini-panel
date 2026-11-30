package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"mpn/internal/backup"
	"mpn/internal/cloudsync"
	"mpn/internal/store"
)

// The number of backups kept on this server can be lower than the number kept in the storage, down to 0. A backup beyond the local
// number is deleted only after the copy of it in the storage is checked, so the only copy is never removed. Without a saved
// number the server keeps as many as the storage does, which is how it worked before.
func backupLocalKey(siteName string) string { return "backup.local." + siteName }

// localFor is the number of backups kept on this server: the saved number, never above keep, or keep itself.
func localFor(st *store.Store, siteName string, keep int) int {
	v, _ := st.Setting(backupLocalKey(siteName), "")
	if n, err := strconv.Atoi(v); err == nil && n >= 0 && n < keep {
		return n
	}
	return keep
}

// backupLocal shows or changes the number of backups kept on this server. It takes effect at the next copy to the storage; nothing
// is deleted here, because the copy of each backup must be checked first.
func backupLocal(args []string) {
	fs := flag.NewFlagSet("backup local", flag.ExitOnError)
	db := fs.String("db", defaultDB, "mpn database path")
	name := fs.String("site", "", "site")
	n := fs.Int("n", -1, "backups to keep on this server, 0 up to the number kept; the same number as kept puts it back to normal; without it the current number is shown")
	asJSON := fs.Bool("json", false, "show the numbers as JSON")
	apply := fs.Bool("apply", false, "save the number")
	_ = fs.Parse(args)
	st := openStore(*db)
	defer st.Close()
	s, err := st.GetSite(*name)
	fail(err)
	keep := keepFor(st, s.Name, defaultBackupKeep)
	if *n < 0 {
		cur := localFor(st, s.Name, keep)
		if *asJSON {
			fmt.Printf("{\"keep\":%d,\"local\":%d,\"cloud\":%t}\n", keep, cur, cloudOn(st, s.Name))
			return
		}
		fmt.Printf("site %s keeps %d backup(s) on this server and %d in the storage\n", s.Name, cur, keep)
		return
	}
	if *n > keep {
		fail(fmt.Errorf("-n must be between 0 and %d, the number of backups kept", keep))
	}
	if *n < keep && !cloudOn(st, s.Name) {
		fail(fmt.Errorf("the copy off the server is not turned on for %q: a backup would have no other copy", s.Name))
	}
	if !*apply {
		fmt.Printf("site %s would keep %d backup(s) on this server, and delete older ones once they are safe in the storage\n", s.Name, *n)
		fmt.Println("# dry run: nothing was changed. Add -apply to save it.")
		return
	}
	requireLinuxRoot()
	fail(st.SetSetting(backupLocalKey(s.Name), strconv.Itoa(*n)))
	fmt.Printf("site %s keeps the %d newest backup(s) on this server\n", s.Name, *n)
	if *n < keep && cloudOn(st, s.Name) {
		// Start a copy now: it checks each older backup in the storage and then deletes it here. Without this they wait for the night.
		if out, err := exec.Command(mpnPath, "cloud", "sync", "-site", s.Name, "-detach", "-apply").CombinedOutput(); err != nil {
			fmt.Printf("the number is saved; the copy could not start now (%s), older backups go at the next copy\n", strings.TrimSpace(string(out)))
		} else {
			fmt.Println("a copy has started in the background; older backups are deleted from this server once they are verified in the storage")
		}
	}
}

func cloudOn(st *store.Store, siteName string) bool {
	v, _ := st.Setting(cloudsync.SiteKey(siteName), "0")
	return v == "1"
}

// pruneLocal deletes the local backups beyond the local number whose copy in the storage is verified. It runs after a copy that
// succeeded. When a backup cannot be checked it stays, and the error is returned.
func pruneLocal(ctx context.Context, r cloudsync.Remote, st *store.Store, siteName string, keep int) error {
	local := localFor(st, siteName, keep)
	if local >= keep {
		return nil
	}
	complete, _ := listStamps(siteName)
	dirOf := func(stamp string) string { return backup.Dir(siteName, stamp) }
	var firstErr error
	old := cloudsync.LocalExpired(complete, local, keep, func(stamp string) bool {
		ok, err := cloudsync.Verified(ctx, r, siteName, stamp, dirOf)
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("backup %s could not be checked in the storage, so it stays: %w", stamp, err)
		}
		return err == nil && ok
	})
	if len(old) > 0 {
		p, err := backup.PrunePlan(siteName, old)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stdout, "deleting %d backup(s) of %s from this server, their copy in the storage is verified: %s\n", len(old), siteName, strings.Join(old, ", "))
		if err := applyPlan(p); err != nil {
			return err
		}
	}
	return firstErr
}
