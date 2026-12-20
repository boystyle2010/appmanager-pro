package updater

import "sync"

// Khoá mỗi app (updater._UPDATE_LOCKS): tay / tự động / Update All chỉ một tiến trình.
// Gói dùng chung (không gắn vào Service) để bước 4.5 khoá lưu compose cùng một chỗ.
var (
	lockMu sync.Mutex
	held   = map[string]bool{}
)

// TryLock chiếm khoá tên app. ok = false → app đang được cập nhật (không chờ).
// unlock luôn an toàn khi ok = true; gọi đúng một lần.
func TryLock(name string) (unlock func(), ok bool) {
	lockMu.Lock()
	defer lockMu.Unlock()
	if held[name] {
		return nil, false
	}
	held[name] = true
	return func() {
		lockMu.Lock()
		delete(held, name)
		lockMu.Unlock()
	}, true
}

// Held = lock.locked() của Python: app này đang bị giữ khoá (không chiếm).
func Held(name string) bool {
	lockMu.Lock()
	defer lockMu.Unlock()
	return held[name]
}
func Busy() map[string]bool {
	lockMu.Lock()
	defer lockMu.Unlock()
	out := map[string]bool{}
	for n, on := range held {
		if on {
			out[n] = true
		}
	}
	return out
}
