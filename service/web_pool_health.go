package service

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Only the managed Web container's network namespace is sampled. CLOSE_WAIT
// is a diagnostic signal, never permission to stop a generation.
func closeWaitCount(port string) int {
	n := 0
	for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(file)
		if err != nil {
			continue
		}
		scan := bufio.NewScanner(f)
		for scan.Scan() {
			fields := strings.Fields(scan.Text())
			if len(fields) >= 4 && fields[3] == "08" && strings.HasSuffix(fields[1], port) {
				n++
			}
		}
		f.Close()
	}
	return n
}

type poolMonitor struct {
	full    map[string]int
	prev    map[string]model.PoolSample
	backlog int
}

func (m *poolMonitor) sample(pending int, samples []model.PoolSample) []textAlert {
	if m.full == nil {
		m.full = make(map[string]int)
		m.prev = make(map[string]model.PoolSample)
	}
	var alerts []textAlert
	if pending >= 4 {
		m.backlog++
	} else {
		m.backlog = 0
	}
	if m.backlog >= 3 && m.backlog%3 == 0 {
		alerts = append(alerts, textAlert{identity: "close-wait:" + common.NodeName, message: fmt.Sprintf("🟠 %s 连续 3 次检测到至少 4 条 CLOSE_WAIT，当前 %d 条，请检查请求排空及数据库代理", common.NodeName, pending)})
	}
	for _, s := range samples {
		if s.Busy >= s.Limit {
			m.full[s.Name]++
		} else {
			m.full[s.Name] = 0
		}
		prior := m.prev[s.Name]
		m.prev[s.Name] = s
		if s.QueryTimeouts > prior.QueryTimeouts {
			alerts = append(alerts, textAlert{identity: "query-timeout:" + common.NodeName + ":" + s.Name, message: fmt.Sprintf("🟠 %s %s 近 10 秒 SQL 超时 %d 次，请核查写入结果再决定是否重试", common.NodeName, s.Name, s.QueryTimeouts-prior.QueryTimeouts)})
		}
		if s.Timeouts > prior.Timeouts || m.full[s.Name] >= 3 && m.full[s.Name]%3 == 0 {
			alerts = append(alerts, textAlert{identity: "pool:" + common.NodeName + ":" + s.Name, message: fmt.Sprintf("🟠 %s %s 数据库连接紧张，占用 %d/%d，近 10 秒取连接超时 %d 次，CLOSE_WAIT %d 条", common.NodeName, s.Name, s.Busy, s.Limit, s.Timeouts-prior.Timeouts, pending)})
		}
		if s.Waits != prior.Waits || s.Timeouts != prior.Timeouts || m.full[s.Name] == 3 {
			common.SysLog(fmt.Sprintf("Web pool %s busy=%d/%d acquired=%d waits=%d wait_ms=%d timeouts=%d close_wait=%d", s.Name, s.Busy, s.Limit, s.Requests, s.Waits, s.WaitTime.Milliseconds(), s.Timeouts, pending))
		}
	}
	return alerts
}

func WatchWebPools(port int, stop <-chan struct{}) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	suffix := fmt.Sprintf(":%04X", port)
	var monitor poolMonitor
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		pending := closeWaitCount(suffix)
		for _, alert := range monitor.sample(pending, model.WebPoolSamples()) {
			alert.queue(15 * time.Minute)
		}
	}
}
