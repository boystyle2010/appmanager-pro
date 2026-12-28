// Code sinh từ app/core/notify.py (T, CHANNEL_TYPES, EVENTS, SECRET_FIELDS, REQUIRED) — giữ giống bản Python.

package notify

// ChannelTypes = CHANNEL_TYPES.
var ChannelTypes = []string{"telegram", "discord", "slack", "teams", "googlechat", "mattermost", "matrix", "signal", "ntfy", "gotify", "bark", "pushover", "pushbullet", "email", "apprise", "webhook", "webpush"}

// Events = EVENTS.
var Events = []string{"update_available", "update_success", "update_failed", "self_update", "app_unhealthy", "server_offline", "disk_low", "security", "vuln_found"}

// Critical = CRITICAL (sorted(CRITICAL) cho API).
var Critical = []string{"app_unhealthy", "disk_low", "security", "server_offline", "update_failed"}

var baseEvents = []string{"update_available", "update_success", "update_failed", "self_update", "app_unhealthy", "disk_low", "security"}

// SecretFields = SECRET_FIELDS (dùng ngoài gói: đếm bí mật trong file .ampbak).
var SecretFields = secretFields

var secretFields = map[string][]string{
	"telegram":   []string{"bot_token"},
	"discord":    []string{"webhook_url"},
	"ntfy":       []string{"token", "topic"},
	"gotify":     []string{"app_token"},
	"webhook":    []string{"url", "secret", "enc_key"},
	"slack":      []string{"webhook_url"},
	"teams":      []string{"webhook_url"},
	"googlechat": []string{"webhook_url"},
	"mattermost": []string{"webhook_url"},
	"matrix":     []string{"access_token"},
	"signal":     []string{"number", "recipients"},
	"bark":       []string{"device_key", "enc_key", "enc_iv"},
	"pushover":   []string{"app_token", "user_key"},
	"pushbullet": []string{"access_token"},
	"email":      []string{"password"},
	"apprise":    []string{"urls", "key"},
	"webpush":    []string{},
}

var requiredFields = map[string][]string{
	"telegram":   []string{"bot_token", "chat_id"},
	"discord":    []string{"webhook_url"},
	"ntfy":       []string{"topic"},
	"gotify":     []string{"server", "app_token"},
	"webhook":    []string{"url"},
	"slack":      []string{"webhook_url"},
	"teams":      []string{"webhook_url"},
	"googlechat": []string{"webhook_url"},
	"mattermost": []string{"webhook_url"},
	"matrix":     []string{"server", "access_token", "room_id"},
	"signal":     []string{"server", "number", "recipients"},
	"bark":       []string{"device_key"},
	"pushover":   []string{"app_token", "user_key"},
	"pushbullet": []string{"access_token"},
	"email":      []string{"host", "sender", "to"},
	"apprise":    []string{"server"},
	"webpush":    []string{},
}

// texts = T (en / vi).
var texts = map[string]map[string]string{
	"en": {
		"update_available": "🆕 Updates available",
		"update_success":   "✅ Updated",
		"update_failed":    "❌ Update failed",
		"rolled_back":      "↩️ Update failed — rolled back",
		"self_update":      "🔄 AppManager Pro",
		"app_unhealthy":    "⚠️ App problem",
		"app_recovered":    "✅ App running again",
		"disk_low":         "💾 Disk almost full",
		"security":         "🔒 Security",
		"test":             "🔔 Test notification",
		"digest":           "🕘 While notifications were quiet",
		"test_body":        "AppManager Pro can reach this channel.",
		"private_body":     "Open AppManager Pro to see the details.",
		"used":             "used",
		"free":             "free",
		"config":           "settings applied",
		"recovery":         "recovered after an interruption",
		"server_offline":   "🔌 Server unreachable",
		"server_online":    "✅ Server reachable again",
		"down_for":         "unreachable for",
		"vuln_found":       "🛡️ New vulnerabilities",
		"n_vuln_one":       "New vulnerabilities in {app}",
		"n_vuln_many":      "New vulnerabilities in {n} apps",
		"n_avail":          "Update available: {v}",
		"n_update_many":    "{n} updates available",
		"n_and_more":       "{names} and {n} more",
		"n_updated":        "Updated to {v}",
		"n_updated_ch":     "Updated to the latest {ch} build",
		"n_failed":         "Update failed",
		"n_rolled":         "Update failed, back on {v}",
		"n_test":           "Notifications are on",
		"n_test_body":      "You'll get alerts on this device.",
		"sec_ip_locked":    "IP {ip} was locked for 15 minutes after repeated failed logins (user: {user}).",
		"sec_2fa_off":      "Two-factor authentication was DISABLED for {user} (IP {ip}).",
		"sec_pw_changed":   "The password of {user} was changed (IP {ip}).",
		"sec_token_new":    "A new API token \"{name}\" ({scope}) was created by {user} (IP {ip}).",
		"sev_CRITICAL":     "critical",
		"sev_HIGH":         "high",
		"sev_MEDIUM":       "medium",
		"sev_LOW":          "low",
		"sev_UNKNOWN":      "unknown",
	},
	"vi": {
		"update_available": "🆕 Có bản cập nhật mới",
		"update_success":   "✅ Đã cập nhật",
		"update_failed":    "❌ Cập nhật thất bại",
		"rolled_back":      "↩️ Cập nhật lỗi — đã quay về bản cũ",
		"self_update":      "🔄 AppManager Pro",
		"app_unhealthy":    "⚠️ App gặp sự cố",
		"app_recovered":    "✅ App đã chạy lại bình thường",
		"disk_low":         "💾 Ổ đĩa sắp đầy",
		"security":         "🔒 Bảo mật",
		"test":             "🔔 Tin thử",
		"digest":           "🕘 Trong giờ im lặng",
		"test_body":        "AppManager Pro gửi được tới kênh này.",
		"private_body":     "Mở AppManager Pro để xem chi tiết.",
		"used":             "đã dùng",
		"free":             "còn trống",
		"config":           "đã áp dụng cấu hình",
		"recovery":         "đã phục hồi sau sự cố",
		"server_offline":   "🔌 Máy chủ mất kết nối",
		"server_online":    "✅ Máy chủ đã kết nối lại",
		"down_for":         "mất kết nối trong",
		"vuln_found":       "🛡️ Lỗ hổng mới",
		"n_vuln_one":       "Lỗ hổng mới trong {app}",
		"n_vuln_many":      "Lỗ hổng mới trong {n} app",
		"n_avail":          "Có bản cập nhật: {v}",
		"n_update_many":    "{n} bản cập nhật mới",
		"n_and_more":       "{names} và {n} app khác",
		"n_updated":        "Đã cập nhật lên {v}",
		"n_updated_ch":     "Đã cập nhật bản {ch} mới nhất",
		"n_failed":         "Cập nhật thất bại",
		"n_rolled":         "Cập nhật lỗi, đã quay về {v}",
		"n_test":           "Thông báo đã bật",
		"n_test_body":      "Thiết bị này sẽ nhận thông báo.",
		"sec_ip_locked":    "IP {ip} bị khoá 15 phút sau nhiều lần đăng nhập sai (tài khoản: {user}).",
		"sec_2fa_off":      "Xác thực 2 lớp (2FA) đã bị TẮT cho tài khoản {user} (IP {ip}).",
		"sec_pw_changed":   "Mật khẩu của {user} vừa được đổi (IP {ip}).",
		"sec_token_new":    "API token mới \"{name}\" (quyền {scope}) vừa được tạo bởi {user} (IP {ip}).",
		"sev_CRITICAL":     "nghiêm trọng",
		"sev_HIGH":         "cao",
		"sev_MEDIUM":       "trung bình",
		"sev_LOW":          "thấp",
		"sev_UNKNOWN":      "chưa rõ",
	},
}
