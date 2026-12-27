package httpapi

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/service"
)

// Windows 宿主以本进程 PID 验证 Worker 身份。
func TestWorkerStatusIndependentOfCatalog(t *testing.T) {
	s := resourceFixture(t)
	o := s.options.ServiceOptions()
	resourceWriteFile(t, o.WorkerPIDFile, fmt.Sprint(os.Getpid()))
	resourceWriteFile(t, filepath.Join(o.CatalogRoot, "default", "meta.json"), "{")
	st, err := service.ReadRecordedStatus(t.Context(), o)
	if err != nil || st.WorkerState != "running" || st.WorkerPID == nil || *st.WorkerPID != os.Getpid() {
		t.Fatal("订阅元数据损坏不应改变进程状态", st.WorkerState, err)
	}
}
