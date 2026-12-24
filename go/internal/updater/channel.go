package updater

import "strings"

// blockPythonSwitch chặn nút chuyển kênh của chính AppManager về bản Python sau khi đã bọc bí mật.
// Cập nhật cùng kênh Go (tag rỗng, beta, go) không bị chặn. Sửa tay tag image thì không chặn được.
func blockPythonSwitch(tag string, isSelf, sealed bool) bool {
	if !isSelf || !sealed {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(tag)) {
	case "latest", "stable", "main":
		return true
	default:
		return false
	}
}
