package filingaudit

import (
	"encoding/csv"
	"os"
	"strings"
	"testing"
)

// pdfContractRows 用途 读取交接契约的表头和逐项数据，不将检查点清单作为生产规则。
// 参数 t 为测试环境，name 为内部协议包中的相对文件名。
// 返回值 跳过表头后的规则或字段清单，读取失败时结束测试。
func pdfContractRows(t *testing.T, name string) [][]string {
	t.Helper()
	file, err := os.Open("../dbfpclient/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil || len(rows) < 2 {
		t.Fatalf("清单读取失败 %v", err)
	}
	return rows[1:]
}

// TestPDFCheckpointContract 用途 验证解析交接清单与当前审核矩阵逐项匹配。
// 参数 t 为仓库内嵌矩阵与离线 CSV 的测试环境。
// 返回值 无，规则、触发口径、章节、执行方式或引用组发生漂移时失败。
func TestPDFCheckpointContract(t *testing.T) {
	matrix, err := parseAuditMatrix(embeddedAuditMatrix)
	if err != nil {
		t.Fatal(err)
	}
	groups := map[string]bool{}
	for _, g := range pdfContractRows(t, "fields.csv") {
		groups[g[0]] = true
	}
	catalog := map[string]matrixCheckpoint{}
	for _, c := range matrix.Checkpoints {
		catalog[c.Rule+"/"+c.ID] = c
	}
	for _, row := range pdfContractRows(t, "testdata/checkpoints.csv") {
		key := row[0] + "/" + row[1]
		actual, ok := catalog[key]
		if !ok || string(actual.Mode) != row[2] || string(actual.When) != row[3] || actual.Report != row[4] {
			t.Errorf("检查点未对齐 %s", key)
		}
		delete(catalog, key)
		for _, group := range strings.Fields(row[5]) {
			if !groups[group] {
				t.Errorf("字段组缺失 %s", group)
			}
		}
	}
	if len(catalog) != 0 || len(groups) != 133 {
		t.Fatalf("有 %d 个检查点未映射，字段组 %d", len(catalog), len(groups))
	}
}
