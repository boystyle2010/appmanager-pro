package pyx

import "sort"

// GetCloseMatches = difflib.get_close_matches(word, possibilities, n, cutoff): tối đa n chuỗi có
// SequenceMatcher(None, x, word).ratio() >= cutoff, điểm cao trước (bằng điểm: chuỗi lớn hơn trước, như heapq.nlargest).
func GetCloseMatches(word string, possibilities []string, n int, cutoff float64) []string {
	b := []rune(word)
	b2j := buildB2J(b)
	type scored struct {
		score float64
		x     string
	}
	var res []scored
	for _, x := range possibilities {
		a := []rune(x)
		if r := ratio(a, b, b2j); r >= cutoff {
			res = append(res, scored{r, x})
		}
	}
	sort.SliceStable(res, func(i, j int) bool {
		if res[i].score != res[j].score {
			return res[i].score > res[j].score
		}
		return res[i].x > res[j].x
	})
	var out []string
	for i := 0; i < len(res) && i < n; i++ {
		out = append(out, res[i].x)
	}
	return out
}

// buildB2J = SequenceMatcher.__chain_b (isjunk=None, autojunk=True: chuỗi ≥ 200 ký tự bỏ phần tử "phổ biến").
func buildB2J(b []rune) map[rune][]int {
	b2j := map[rune][]int{}
	for i, r := range b {
		b2j[r] = append(b2j[r], i)
	}
	if n := len(b); n >= 200 {
		ntest := n/100 + 1
		for r, idx := range b2j {
			if len(idx) > ntest {
				delete(b2j, r)
			}
		}
	}
	return b2j
}

// ratio = SequenceMatcher.ratio(): 2*M / T với M = tổng độ dài các khối khớp (get_matching_blocks).
func ratio(a, b []rune, b2j map[rune][]int) float64 {
	t := len(a) + len(b)
	if t == 0 {
		return 1.0
	}
	matches := 0
	type rng struct{ alo, ahi, blo, bhi int }
	queue := []rng{{0, len(a), 0, len(b)}}
	for len(queue) > 0 {
		q := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		i, j, k := longestMatch(a, b, b2j, q.alo, q.ahi, q.blo, q.bhi)
		if k > 0 {
			matches += k
			if q.alo < i && q.blo < j {
				queue = append(queue, rng{q.alo, i, q.blo, j})
			}
			if i+k < q.ahi && j+k < q.bhi {
				queue = append(queue, rng{i + k, q.ahi, j + k, q.bhi})
			}
		}
	}
	return 2.0 * float64(matches) / float64(t)
}

// longestMatch = find_longest_match (không có phần tử rác: chỉ có bước mở rộng qua phần tử "phổ biến" bị bỏ khỏi b2j).
func longestMatch(a, b []rune, b2j map[rune][]int, alo, ahi, blo, bhi int) (int, int, int) {
	besti, bestj, bestsize := alo, blo, 0
	j2len := map[int]int{}
	for i := alo; i < ahi; i++ {
		newj2len := map[int]int{}
		for _, j := range b2j[a[i]] {
			if j < blo {
				continue
			}
			if j >= bhi {
				break
			}
			k := j2len[j-1] + 1
			newj2len[j] = k
			if k > bestsize {
				besti, bestj, bestsize = i-k+1, j-k+1, k
			}
		}
		j2len = newj2len
	}
	for besti > alo && bestj > blo && a[besti-1] == b[bestj-1] {
		besti, bestj, bestsize = besti-1, bestj-1, bestsize+1
	}
	for besti+bestsize < ahi && bestj+bestsize < bhi && a[besti+bestsize] == b[bestj+bestsize] {
		bestsize++
	}
	return besti, bestj, bestsize
}
