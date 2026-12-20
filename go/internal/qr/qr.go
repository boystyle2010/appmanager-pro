// Package qr tạo mã QR (chế độ byte) và vẽ SVG giống hệt segno của bản Python
// (segno.make(uri, error="m").save(kind="svg", scale=5, border=2, …) trong auth.totp_qr_svg):
// cùng cách chọn phiên bản, tự nâng mức sửa lỗi (boost_error), chọn mặt nạ theo điểm phạt, vẽ đường SVG.
// Chỉ dùng cho chuỗi otpauth:// (ASCII, có chữ thường → luôn là chế độ byte, không bao giờ là Micro QR).
package qr

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Mức sửa lỗi.
const (
	L = iota
	M
	Q
	H
)

// Code là mã QR đã tạo: Matrix[i][j] = 1 (tối) / 0 (sáng), không có viền.
type Code struct {
	Matrix  [][]byte
	Version int
	Level   int
	Mask    int
}

// ErrUnsupported: nội dung không phải chế độ byte thuần ASCII (segno sẽ chọn chế độ khác) hoặc quá dài.
var ErrUnsupported = errors.New("qr: unsupported content")

func ccBits(version int) int {
	if version < 10 {
		return 8
	}
	return 16
}

func isAlnum(s string) bool {
	const chars = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ $%*+-./:"
	for _, c := range s {
		if !strings.ContainsRune(chars, c) {
			return false
		}
	}
	return true
}

// Encode = segno.encoder.encode(content, error=level) cho QR thường, chế độ byte.
func Encode(text string, level int) (*Code, error) {
	if len(text) < 20 || isAlnum(text) {
		return nil, ErrUnsupported // ngắn → segno có thể chọn Micro QR; chỉ số/chữ hoa → chế độ khác
	}
	for i := 0; i < len(text); i++ {
		if text[i] >= 0x80 {
			return nil, ErrUnsupported
		}
	}
	data := []byte(text)
	bitLen := func(v int) int { return 4 + ccBits(v) + 8*len(data) }
	version := 0
	for v := 1; v <= 40; v++ {
		if symbolCapacity[v][level] >= bitLen(v) {
			version = v
			break
		}
	}
	if version == 0 {
		return nil, ErrUnsupported
	}
	// boost_error_level: L → M → Q → H khi vẫn vừa cùng phiên bản.
	for lv := level + 1; lv <= H; lv++ {
		if symbolCapacity[version][lv] >= bitLen(version) {
			level = lv
		} else {
			break
		}
	}
	var bits []byte
	put := func(val, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, byte(val>>i&1))
		}
	}
	put(4, 4)
	put(len(data), ccBits(version))
	for _, b := range data {
		put(int(b), 8)
	}
	capacity := symbolCapacity[version][level]
	bits = append(bits, make([]byte, min(capacity-len(bits), 4))...) // terminator
	bits = append(bits, make([]byte, 8-len(bits)%8)...)              // như segno: thêm 8 bit 0 cả khi đã tròn byte
	for i, n := 0, capacity/8-len(bits)/8; i < n; i++ {
		if i%2 == 0 {
			put(0xEC, 8)
		} else {
			put(0x11, 8)
		}
	}
	codewords := make([]byte, len(bits)/8)
	for i := range codewords {
		for k := 0; k < 8; k++ {
			codewords[i] = codewords[i]<<1 | bits[i*8+k]
		}
	}
	final := finalMessage(version, level, codewords)
	size := version*4 + 17
	m := newMatrix(size)
	addFinders(m)
	addAlignment(m)
	if err := addCodewords(m, final); err != nil {
		return nil, err
	}
	mask, m := bestMask(m)
	addFormatInfo(m, level, mask)
	addVersionInfo(m, version)
	return &Code{Matrix: m, Version: version, Level: level, Mask: mask}, nil
}

// finalMessage = make_final_message(): khối dữ liệu + mã sửa lỗi xen kẽ, thành chuỗi bit (+ bit dư).
func finalMessage(version, level int, cw []byte) []byte {
	var dataBlocks, ecBlocks [][]byte
	pos := 0
	for _, e := range eccTable[version][level] {
		nErr := e.total - e.data
		gen := genPoly[nErr]
		for b := 0; b < e.blocks; b++ {
			end := min(pos+e.data, len(cw))
			block := append([]byte(nil), cw[pos:end]...)
			pos = end
			dataBlocks = append(dataBlocks, block)
			eb := append(append([]byte(nil), block...), make([]byte, nErr)...)
			for k := range block {
				coef := eb[k]
				if coef != 0 {
					lc := int(galoisLog[coef])
					for n := 0; n < nErr; n++ {
						eb[k+n+1] ^= galoisExp[lc+int(gen[n])]
					}
				}
			}
			ecBlocks = append(ecBlocks, eb[len(block):])
		}
	}
	var out []byte
	inter := func(blocks [][]byte) {
		maxLen := 0
		for _, b := range blocks {
			maxLen = max(maxLen, len(b))
		}
		for i := 0; i < maxLen; i++ {
			for _, b := range blocks {
				if i < len(b) {
					for k := 7; k >= 0; k-- {
						out = append(out, b[i]>>k&1)
					}
				}
			}
		}
	}
	inter(dataBlocks)
	inter(ecBlocks)
	rem := 0
	switch {
	case version >= 2 && version <= 6:
		rem = 7
	case version >= 14 && version <= 20, version >= 28 && version <= 34:
		rem = 3
	case version >= 21 && version <= 27:
		rem = 4
	}
	return append(out, make([]byte, rem)...)
}

// newMatrix = make_matrix(): ô chưa đặt = 2, vùng format / version = 0, có timing pattern.
func newMatrix(size int) [][]byte {
	m := make([][]byte, size)
	for i := range m {
		m[i] = make([]byte, size)
		for j := range m[i] {
			m[i][j] = 2
		}
	}
	if size > 41 {
		for i := 0; i < 6; i++ {
			m[i][size-11], m[i][size-10], m[i][size-9] = 0, 0, 0
			m[size-11][i], m[size-10][i], m[size-9][i] = 0, 0, 0
		}
	}
	neg := func(i int) int { // chỉ số âm kiểu Python (-0 = 0)
		if i == 0 {
			return 0
		}
		return size - i
	}
	for i := 0; i < 9; i++ {
		m[i][8] = 0
		m[8][i] = 0
		m[neg(i)][8] = 0
		m[8][neg(i)] = 0
	}
	bit := byte(1)
	for i := 8; i < size-8; i++ {
		m[i][6] = bit
		m[6][i] = bit
		bit ^= 1
	}
	return m
}

var finderPattern = [9][9]byte{
	{0, 0, 0, 0, 0, 0, 0, 0, 0},
	{0, 1, 1, 1, 1, 1, 1, 1, 0},
	{0, 1, 0, 0, 0, 0, 0, 1, 0},
	{0, 1, 0, 1, 1, 1, 0, 1, 0},
	{0, 1, 0, 1, 1, 1, 0, 1, 0},
	{0, 1, 0, 1, 1, 1, 0, 1, 0},
	{0, 1, 0, 0, 0, 0, 0, 1, 0},
	{0, 1, 1, 1, 1, 1, 1, 1, 0},
	{0, 0, 0, 0, 0, 0, 0, 0, 0},
}

func addFinders(m [][]byte) {
	size := len(m)
	for _, c := range [][2]int{{0, 0}, {0, size - 8}, {size - 8, 0}} {
		i, j := c[0], c[1]
		off, sep := 0, 1
		if i == 0 {
			off = 1
		}
		if j != 0 {
			sep = 0
		}
		for r := 0; r < 8; r++ {
			copy(m[i+r][j:j+8], finderPattern[off+r][sep:sep+8])
		}
	}
}

var alignPattern = [25]byte{1, 1, 1, 1, 1, 1, 0, 0, 0, 1, 1, 0, 1, 0, 1, 1, 0, 0, 0, 1, 1, 1, 1, 1, 1}

func addAlignment(m [][]byte) {
	version := (len(m) - 17) / 4
	if version < 2 {
		return
	}
	pos := alignmentPos[version-2]
	lo, hi := pos[0], pos[len(pos)-1]
	for _, x := range pos {
		for _, y := range pos {
			if (x == lo && y == lo) || (x == lo && y == hi) || (x == hi && y == lo) {
				continue
			}
			for r := 0; r < 5; r++ {
				copy(m[x-2+r][y-2:y+3], alignPattern[r*5:r*5+5])
			}
		}
	}
}

func addCodewords(m [][]byte, cw []byte) error {
	size := len(m)
	idx := 0
	for right := size - 1; right > 0; right -= 2 {
		r := right
		if r <= 6 {
			r--
		}
		for vertical := 0; vertical < size; vertical++ {
			for z := 0; z < 2; z++ {
				j := r - z
				upwards := r&2 == 0
				if j < 6 {
					upwards = !upwards
				}
				i := vertical
				if upwards {
					i = size - 1 - vertical
				}
				if m[i][j] == 2 && idx < len(cw) {
					m[i][j] = cw[idx]
					idx++
				}
			}
		}
	}
	if idx != len(cw) {
		return fmt.Errorf("qr: placed %d of %d bits", idx, len(cw))
	}
	return nil
}

var maskFns = [8]func(i, j int) bool{
	func(i, j int) bool { return (i+j)&1 == 0 },
	func(i, j int) bool { return i&1 == 0 },
	func(i, j int) bool { return j%3 == 0 },
	func(i, j int) bool { return (i+j)%3 == 0 },
	func(i, j int) bool { return (i/2+j/3)&1 == 0 },
	func(i, j int) bool { t := i * j; return t&1+t%3 == 0 },
	func(i, j int) bool { t := i * j; return (t&1+t%3)&1 == 0 },
	func(i, j int) bool { return ((i+j)&1+(i*j)%3)&1 == 0 },
}

// bestMask = find_and_apply_best_mask(): điểm phạt nhỏ nhất (bằng nhau → mặt nạ số nhỏ hơn).
func bestMask(m [][]byte) (int, [][]byte) {
	size := len(m)
	fm := newMatrix(size)
	addFinders(fm)
	addAlignment(fm)
	fm[size-8][8] = 1
	best, bestScore := -1, math.MaxInt
	var bestM [][]byte
	for n, fn := range maskFns {
		c := make([][]byte, size)
		for i := range m {
			c[i] = append([]byte(nil), m[i]...)
			for j := range c[i] {
				if fm[i][j] > 1 && fn(i, j) {
					c[i][j] ^= 1
				}
			}
		}
		if s := penalty(c); s < bestScore {
			best, bestScore, bestM = n, s, c
		}
	}
	return best, bestM
}

// penalty = mask_scores() của segno (N1 + N2 + N3 + N4), kể cả cách đếm N3 riêng của segno.
func penalty(m [][]byte) int {
	size := len(m)
	n3 := func(seq []byte) int {
		pat := []byte{1, 0, 1, 1, 1, 0, 1}
		find := func(from int) int {
			for i := max(from, 0); i+7 <= len(seq); i++ {
				ok := true
				for k := range pat {
					if seq[i+k] != pat[k] {
						ok = false
						break
					}
				}
				if ok {
					return i
				}
			}
			return -1
		}
		anyDark := func(a, b int) bool {
			a, b = max(a, 0), min(b, size)
			for k := a; k < b; k++ {
				if seq[k] != 0 {
					return true
				}
			}
			return false
		}
		count := 0
		for idx := find(0); idx != -1; {
			off := idx + 7
			if idx == 0 || idx == size-7 || !anyDark(idx-4, idx) || !anyDark(off, off+4) {
				count += 40
			} else {
				off = idx + 4
			}
			idx = find(off)
		}
		return count
	}
	s1, s2, s3, dark := 0, 0, 0, 0
	col := make([]byte, size)
	for i := 0; i < size; i++ {
		row := m[i]
		rowPrev, colPrev := -1, -1
		rc, cc := 0, 0
		for j := 0; j < size; j++ {
			rb, cb := int(row[j]), int(m[j][i])
			col[j] = byte(cb)
			dark += rb
			if rb == rowPrev {
				rc++
			} else {
				if rc >= 5 {
					s1 += rc - 2
				}
				rc = 1
			}
			if cb == colPrev {
				cc++
			} else {
				if cc >= 5 {
					s1 += cc - 2
				}
				cc = 1
			}
			if i > 0 && j > 0 && rb == rowPrev && rowPrev == int(m[i-1][j]) && rowPrev == int(m[i-1][j-1]) {
				s2 += 3
			}
			rowPrev, colPrev = rb, cb
		}
		s3 += n3(row) + n3(col)
		if rc >= 5 {
			s1 += rc - 2
		}
		if cc >= 5 {
			s1 += cc - 2
		}
	}
	percent := float64(dark) / float64(size*size)
	d := percent*100 - 50
	if d < 0 {
		d = -d
	}
	return s1 + s2 + s3 + 10*int(d/5)
}

func addFormatInfo(m [][]byte, level, mask int) {
	size := len(m)
	fmtIdx := mask + [4]int{0x08, 0x00, 0x18, 0x10}[level] // L, M, Q, H
	info := formatInfo[fmtIdx]
	voff, hoff := 0, 0
	for i := 0; i < 8; i++ {
		vbit := byte(info >> i & 1)
		hbit := byte(info >> (14 - i) & 1)
		if i == 6 {
			voff++
			hoff = 1
		}
		m[i+voff][8] = vbit
		m[8][i+hoff] = hbit
		m[8][size-1-i] = vbit
		m[size-1-i][8] = hbit
	}
	m[size-8][8] = 1
}

func addVersionInfo(m [][]byte, version int) {
	if version < 7 {
		return
	}
	size := len(m)
	info := versionInfo[version-7]
	for i := 0; i < 6; i++ {
		b1, b2, b3 := byte(info>>(i*3)&1), byte(info>>(i*3+1)&1), byte(info>>(i*3+2)&1)
		m[size-11][i], m[size-10][i], m[size-9][i] = b1, b2, b3
		m[i][size-11], m[i][size-10], m[i][size-9] = b1, b2, b3
	}
}

// SVG = segno QRCode.save(kind="svg", scale, border, dark, light) với màu đã ở dạng ngắn nhất (#fff, #0f172a).
func (c *Code) SVG(scale, border int, dark, light string) string {
	size := len(c.Matrix)
	width := (size + 2*border) * scale
	full := width / scale
	var b strings.Builder
	// Đường tối: matrix_to_lines (y lệch 0,5) rồi toạ độ tương đối như segno.
	px, py := 0.0, 0.0
	first := true
	emit := func(x1, x2 int, y float64) {
		if first {
			b.WriteByte('M')
		} else {
			b.WriteByte('m')
		}
		dy := y - py
		ys := strconv.FormatFloat(dy, 'f', -1, 64)
		if dy == float64(int(dy)) {
			ys = strconv.Itoa(int(dy))
		}
		fmt.Fprintf(&b, "%d %sh%d", x1-int(px), ys, x2-x1)
		px, py = float64(x2), y
		first = false
	}
	y := float64(border) + 0.5 - 1
	last := byte(1)
	for _, row := range c.Matrix {
		x1, x2 := border, border
		y++
		for _, bit := range row {
			if last != bit && bit == 0 {
				emit(x1, x2, y)
				x1 = x2
			}
			x2++
			if bit == 0 {
				x1++
			}
			last = bit
		}
		if last != 0 {
			emit(x1, x2, y)
			last = 0
		}
	}
	darkPath := `<path class="qrline" stroke="` + dark + `" d="` + b.String() + `"/>`
	bg := fmt.Sprintf(`<path fill="%s" d="M0 0h%dv%dh-%dz"/>`, light, full, full, full)
	paths := []string{bg, darkPath}
	if len(darkPath) <= len(bg) {
		paths = []string{darkPath, bg}
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>`+"\n"+
		`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" class="segno"><g transform="scale(%d)">%s%s</g></svg>`+"\n",
		width, width, scale, paths[0], paths[1])
}

// TOTPSVG = auth.totp_qr_svg(): "" khi không tạo được (người dùng nhập khoá thủ công).
func TOTPSVG(uri string) string {
	c, err := Encode(uri, M)
	if err != nil {
		return ""
	}
	return c.SVG(5, 2, "#0f172a", "#fff")
}
