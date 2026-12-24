package auth

import (
	"sync"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
)

func TestLockIPSerializes(t *testing.T) {
	d, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	s := New(d, nil)
	var mu sync.Mutex
	in, max := 0, 0
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, unlock := s.LockIP("203.0.113.5")
			defer unlock()
			mu.Lock()
			in++
			if in > max {
				max = in
			}
			mu.Unlock()
			time.Sleep(30 * time.Millisecond)
			mu.Lock()
			in--
			mu.Unlock()
		}()
	}
	wg.Wait()
	if max != 1 {
		t.Fatalf("same IP ran %d attempts at once", max)
	}
}
