package webui

import (
	"net/http"
	"strings"
	"testing"
)

// go test ./internal/webui -run '^$' -bench RunsExportAnswer -benchtime 10x
func BenchmarkRunsExportAnswer(b *testing.B) {
	c := login(&testing.T{})
	seedRunsBench(b, c, 50000)
	for _, u := range []string{"/api/runs/export?lang=zh", "/api/runs/export?format=jsonl", "/api/runs/export?lang=zh&task_id=tb03", "/api/runs/export?lang=zh&status=failed"} {
		b.Run(strings.TrimPrefix(u, "/api/runs/export"), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if rr := c.do(http.MethodGet, u, "", nil); rr.Code != 200 {
					b.Fatalf("%s: %d", u, rr.Code)
				}
			}
		})
	}
}
