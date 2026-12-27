// Command lockprobe exercises the shared execution lock volume from inside a
// backend container. It is the cross-container witness for ticket 20: two
// processes with different deployment IDs contend for the same account digest
// on the rig's isolated lock volume copy.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"nofx/accountlock"
)

func main() {
	dir := flag.String("dir", "/execution", "lock volume directory")
	deployment := flag.String("deployment", "", "this process's deployment ID")
	key := flag.String("account-key", "", "real account digest")
	mode := flag.String("mode", "try", "hold|try|release")
	hold := flag.Duration("hold", 30*time.Second, "how long hold keeps the lock")
	to := flag.String("to", "", "handoff receiver (release mode)")
	handoffID := flag.String("handoff-id", "", "handoff ID (release mode)")
	flag.Parse()
	if *deployment == "" || *key == "" {
		fmt.Fprintln(os.Stderr, "lockprobe: --deployment and --account-key are required")
		os.Exit(2)
	}
	if err := run(*dir, *deployment, *key, *mode, *hold, *to, *handoffID); err != nil {
		if errors.Is(err, accountlock.ErrBusy) {
			fmt.Printf("refused account=%s code=ACCOUNT_BUSY\n", *key)
		} else if errors.Is(err, accountlock.ErrHandoffRequired) {
			fmt.Printf("refused account=%s code=ACCOUNT_HANDOFF_REQUIRED\n", *key)
		} else {
			fmt.Printf("refused account=%s code=ERROR error=%v\n", *key, err)
		}
		os.Exit(1)
	}
}

func run(dir, deployment, key, mode string, hold time.Duration, to, handoffID string) error {
	switch mode {
	case "release":
		return accountlock.Handoff(dir, key, deployment, to, handoffID, "lockprobe")
	case "try":
		domain, err := accountlock.Open(dir, deployment)
		if err != nil {
			return err
		}
		lock, created, err := acquireAndCheck(domain, key)
		if err != nil {
			return err
		}
		if err := domain.RecordOwner(accountlock.Owner{
			AccountKey: key, DeploymentID: deployment, State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}); err != nil {
			_ = lock.Release()
			return err
		}
		fmt.Printf("acquired account=%s deployment=%s\n", key, deployment)
		if created {
			return lock.Release()
		}
		return nil
	case "hold":
		domain, err := accountlock.Open(dir, deployment)
		if err != nil {
			return err
		}
		lock, created, err := acquireAndCheck(domain, key)
		if err != nil {
			return err
		}
		if err := domain.RecordOwner(accountlock.Owner{
			AccountKey: key, DeploymentID: deployment, State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}); err != nil {
			_ = lock.Release()
			return err
		}
		fmt.Printf("acquired account=%s deployment=%s\n", key, deployment)
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
		select {
		case <-time.After(hold):
		case <-stop:
		}
		if created {
			return lock.Release()
		}
		return nil
	default:
		return fmt.Errorf("unknown mode %q", mode)
	}
}

// acquireAndCheck takes the kernel lock and then applies the same environment
// ownership rule the backend uses: a free lock does not move an account that is
// still assigned to another deployment.
func acquireAndCheck(domain *accountlock.Domain, key string) (*accountlock.Lock, bool, error) {
	lock, created, err := domain.AcquireExclusive(key)
	if err != nil {
		return nil, false, err
	}
	if err := domain.CheckOwner(key); err != nil {
		if created {
			_ = lock.Release()
		}
		return nil, false, err
	}
	return lock, created, nil
}
