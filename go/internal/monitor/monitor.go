// Package monitor = app/core/system_monitor.py (Task Manager: CPU / RAM / mạng / ổ đĩa từng container)
// + get_docker_disk_usage() của system_prune.py (trang Bộ nhớ & SSD).
package monitor

import (
	"context"
	"strconv"
	"strings"
	"sync"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// PyRound = round(x, n) của Python (làm tròn đúng giá trị nhị phân, nửa về chẵn — giống strconv 'f').
func PyRound(x float64, n int) jsonx.PyFloat {
	f, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', n, 64), 64)
	return jsonx.PyFloat(f)
}

// FormatBytes = format_bytes() của system_monitor.py ("512 B", "1.5 MB").
func FormatBytes(num float64) string {
	val := max(0, num)
	for _, unit := range []string{"B", "KB", "MB", "GB", "TB"} {
		if val < 1024.0 || unit == "TB" {
			if unit == "B" {
				return strconv.FormatInt(int64(val), 10) + " B"
			}
			return strconv.FormatFloat(val, 'f', 1, 64) + " " + unit
		}
		val /= 1024.0
	}
	return strconv.FormatFloat(val, 'f', 1, 64) + " TB"
}

type meta struct {
	title, icon string
	isSelf      bool
}

// num = giá trị số JSON (int của Python: số nguyên giữ int, số thực giữ float).
type num struct {
	i     int64
	f     float64
	isInt bool
}

func numOf(v any) num {
	i, f, ok := docker.Num(v)
	if !ok {
		return num{isInt: true}
	}
	if n, isN := v.(interface{ Int64() (int64, error) }); isN {
		if _, err := n.Int64(); err == nil {
			return num{i: i, f: f, isInt: true}
		}
		return num{i: i, f: f}
	}
	return num{i: i, f: f, isInt: true}
}

// or0 = `x or 0`: thiếu / null / 0 → 0.
func get(o docker.Obj, k string) num {
	if o == nil {
		return num{isInt: true}
	}
	return numOf(o[k])
}

func (n num) val() any {
	if n.isInt {
		return n.i
	}
	return jsonx.PyFloat(n.f)
}

func (n num) zero() bool { return n.f == 0 }

func add(a, b num) num {
	if a.isInt && b.isInt {
		return num{i: a.i + b.i, f: float64(a.i + b.i), isInt: true}
	}
	return num{i: int64(a.f + b.f), f: a.f + b.f}
}

func sub(a, b num) num {
	if a.isInt && b.isInt {
		return num{i: a.i - b.i, f: float64(a.i - b.i), isInt: true}
	}
	return num{i: int64(a.f - b.f), f: a.f - b.f}
}

func calcStat(ctx context.Context, dc *docker.Client, c docker.Obj, m map[string]meta) jsonx.Ordered {
	name := docker.Name(c)
	mt := m[name]
	title := mt.title
	if title == "" {
		title = name
	}
	status := docker.S(docker.M(c, "State"), "Status")
	row := map[string]any{}
	order := []string{"id", "name", "title", "icon", "is_self", "status", "cpu_pct", "mem_bytes", "mem_limit", "mem_pct",
		"mem_text", "net_rx", "net_tx", "net_rx_text", "net_tx_text", "blk_read", "blk_write", "pids"}
	row["id"], row["name"], row["title"], row["icon"], row["is_self"], row["status"] = docker.ShortID(c), name, title, mt.icon, mt.isSelf, status
	row["cpu_pct"], row["mem_bytes"], row["mem_limit"], row["mem_pct"], row["mem_text"] = jsonx.PyFloat(0), int64(0), int64(0), jsonx.PyFloat(0), "0 MB"
	row["net_rx"], row["net_tx"], row["net_rx_text"], row["net_tx_text"] = int64(0), int64(0), "0 B", "0 B"
	row["blk_read"], row["blk_write"], row["pids"] = int64(0), int64(0), int64(0)
	out := func() jsonx.Ordered {
		o := make(jsonx.Ordered, 0, len(order))
		for _, k := range order {
			o = append(o, jsonx.KV{Key: k, Val: row[k]})
		}
		return o
	}
	if status != "running" {
		return out()
	}
	stats, err := dc.Stats(ctx, docker.S(c, "Id"))
	if err != nil {
		return out()
	}
	// 1. CPU % (chuẩn Docker CLI)
	cpuStats, precpu := docker.M(stats, "cpu_stats"), docker.M(stats, "precpu_stats")
	cpuDelta := sub(get(docker.M(cpuStats, "cpu_usage"), "total_usage"), get(docker.M(precpu, "cpu_usage"), "total_usage"))
	sysDelta := sub(get(cpuStats, "system_cpu_usage"), get(precpu, "system_cpu_usage"))
	online := get(cpuStats, "online_cpus")
	if online.zero() {
		per, _ := docker.M(cpuStats, "cpu_usage")["percpu_usage"].([]any)
		online = num{i: int64(len(per)), f: float64(len(per)), isInt: true}
		if len(per) == 0 {
			online = num{i: 1, f: 1, isInt: true}
		}
	}
	if sysDelta.f > 0 && cpuDelta.f > 0 {
		row["cpu_pct"] = PyRound((cpuDelta.f/sysDelta.f)*online.f*100.0, 1)
	}
	// 2. RAM (cgroup v1 & v2: trừ inactive_file / cache giống docker stats)
	mem := docker.M(stats, "memory_stats")
	memRaw := get(mem, "usage")
	sb := docker.M(mem, "stats")
	cache := num{isInt: true}
	if v, ok := sb["inactive_file"]; ok {
		cache = numOf(v)
	} else {
		cache = get(sb, "cache")
	}
	used := sub(memRaw, cache)
	if used.f < 0 {
		used = num{isInt: true}
	}
	limit := get(mem, "limit")
	row["mem_bytes"], row["mem_limit"], row["mem_text"] = used.val(), limit.val(), FormatBytes(used.f)
	if limit.f > 0 {
		row["mem_pct"] = PyRound((used.f/limit.f)*100.0, 1)
	}
	// 3. Mạng
	rx, tx := num{isInt: true}, num{isInt: true}
	nets := docker.M(stats, "networks")
	for _, k := range sortedKeys(nets) {
		n, _ := nets[k].(map[string]any)
		rx, tx = add(rx, get(n, "rx_bytes")), add(tx, get(n, "tx_bytes"))
	}
	row["net_rx"], row["net_tx"], row["net_rx_text"], row["net_tx_text"] = rx.val(), tx.val(), FormatBytes(rx.f), FormatBytes(tx.f)
	// 4. Ổ đĩa & số tiến trình
	rd, wr := num{isInt: true}, num{isInt: true}
	entries, _ := docker.M(stats, "blkio_stats")["io_service_bytes_recursive"].([]any)
	for _, e := range entries {
		eo, _ := e.(map[string]any)
		op, _ := eo["op"].(string)
		switch strings.ToLower(op) {
		case "read":
			rd = add(rd, get(eo, "value"))
		case "write":
			wr = add(wr, get(eo, "value"))
		}
	}
	row["blk_read"], row["blk_write"], row["pids"] = rd.val(), wr.val(), get(docker.M(stats, "pids_stats"), "current").val()
	return out()
}

func sortedKeys(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	// thứ tự cộng không đổi kết quả số nguyên; giữ cố định cho số thực
	for i := 1; i < len(ks); i++ {
		for j := i; j > 0 && ks[j] < ks[j-1]; j-- {
			ks[j], ks[j-1] = ks[j-1], ks[j]
		}
	}
	return ks
}

// Snapshot = collect_task_manager_snapshot().
func Snapshot(ctx context.Context, dc *docker.Client, svc *apps.Service) (jsonx.Ordered, error) {
	info, err := dc.Info(ctx)
	if err != nil {
		return nil, err
	}
	hostCPUs := docker.Int(info["NCPU"])
	if hostCPUs == 0 {
		hostCPUs = 1
	}
	memTotal := docker.Int(info["MemTotal"])
	l, err := svc.ListAll(ctx, false)
	if err != nil {
		return nil, err
	}
	m := map[string]meta{}
	for _, a := range l.Apps {
		icon, _ := a.Get("icon")
		self, _ := a.Get("is_self")
		is, _ := icon.(string)
		b, _ := self.(bool)
		m[a.Name] = meta{title: a.Title, icon: is, isSelf: b}
	}
	containers, err := dc.Containers(ctx, true)
	if err != nil {
		return nil, err
	}
	var running, stopped []docker.Obj
	for _, c := range containers {
		if docker.S(docker.M(c, "State"), "Status") == "running" {
			running = append(running, c)
		} else {
			stopped = append(stopped, c)
		}
	}
	rows := make([]jsonx.Ordered, len(running))
	var wg sync.WaitGroup
	sem := make(chan struct{}, min(10, max(2, len(running))))
	for i, c := range running {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			rows[i] = calcStat(ctx, dc, c, m)
		}()
	}
	wg.Wait()
	for _, c := range stopped {
		rows = append(rows, calcStat(ctx, dc, c, m))
	}
	totalCPU, totalMem := 0.0, num{isInt: true}
	tasks := make([]any, len(rows))
	for i, r := range rows {
		tasks[i] = r
		cpu, _ := r.Get("cpu_pct")
		totalCPU += float64(cpu.(jsonx.PyFloat))
		mb, _ := r.Get("mem_bytes")
		totalMem = add(totalMem, numOf(mb))
	}
	memPct := jsonx.PyFloat(0)
	if memTotal > 0 {
		memPct = PyRound((totalMem.f/float64(memTotal))*100.0, 1)
	}
	return jsonx.Ordered{
		{Key: "host", Val: jsonx.Ordered{
			{Key: "cpus", Val: hostCPUs}, {Key: "mem_total", Val: memTotal}, {Key: "mem_total_text", Val: FormatBytes(float64(memTotal))},
			{Key: "containers_cpu_pct", Val: PyRound(totalCPU, 1)}, {Key: "containers_mem_bytes", Val: totalMem.val()},
			{Key: "containers_mem_text", Val: FormatBytes(totalMem.f)}, {Key: "containers_mem_pct", Val: memPct},
			{Key: "running", Val: len(running)}, {Key: "total", Val: len(containers)},
		}},
		{Key: "tasks", Val: tasks},
	}, nil
}
