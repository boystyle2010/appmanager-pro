package notify

import "testing"

func TestDigitsInt64CapsBeforeOverflow(t *testing.T) {
	const cap = int64(1) << 40
	if got := digitsInt64("1099511627776"); got != cap { // đúng 2^40
		t.Fatalf("exact cap %d", got)
	}
	if got := digitsInt64("1099511627777"); got != cap { // vừa vượt trần
		t.Fatalf("over cap %d", got)
	}
	// 40 chữ số: nhân v*10 không được bọc vòng thành số âm
	long := "9999999999999999999999999999999999999999"
	if got := digitsInt64(long); got != cap {
		t.Fatalf("long %d", got)
	}
	if got := digitsInt("8080"); got != 8080 {
		t.Fatalf("port %d", got)
	}
	v, ok := pyInt("-42")
	if !ok || v != -42 {
		t.Fatalf("pyInt %v %d", ok, v)
	}
}
