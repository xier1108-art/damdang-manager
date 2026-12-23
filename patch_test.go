package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const extDoc = `{"items":[{"id":"a","title":"가학교 관급","amount":1000,"status":"진행","endDate":"2026-12-30","note":"메모","updatedAt":"2026-01-01T00:00:00.000Z"},{"id":"b","title":"나","amount":5}]}`

func extSetup(t *testing.T) {
	t.Helper()
	old := dataDir
	dataDir, extWaiting = t.TempDir(), nil
	t.Cleanup(func() { dataDir, extWaiting = old, nil })
	if err := os.WriteFile(dataPath(), []byte(extDoc), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readItem(t *testing.T, b []byte, id string) map[string]any {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	return docItems(d)[id]
}

func TestPatchApply(t *testing.T) {
	extSetup(t)
	c := extChange{ID: "a", Source: "변경계약서 1", Expect: map[string]any{"amount": float64(1000)}, Set: map[string]any{"amount": float64(900)}, Note: "[변경] 1,000 → 900"}
	res, err := applyExt([]extChange{c})
	if err != nil || res[0].Status != "반영" {
		t.Fatalf("%+v %v", res, err)
	}
	b, _ := os.ReadFile(dataPath())
	x := readItem(t, b, "a")
	if x["amount"] != float64(900) || x["note"] != "메모\n[변경] 1,000 → 900" || len(x["history"].([]any)) != 1 || !strings.Contains(string(b), "→ 900") {
		t.Fatalf("%+v", x)
	}
	if res, _ = applyExt([]extChange{c}); res[0].Status != "이미 반영" {
		t.Fatalf("같은 공문을 두 번 반영: %+v", res)
	}
	c.Source = "변경계약서 2" // 변경 전 금액이 대장과 다름
	c.Set = map[string]any{"amount": float64(800)}
	if res, _ = applyExt([]extChange{c}); res[0].Status != "건너뜀" {
		t.Fatalf("%+v", res)
	}
	c.Set = map[string]any{"name": "x"}
	if res, _ = applyExt([]extChange{c}); res[0].Status != "건너뜀" {
		t.Fatalf("허용 안 된 칸: %+v", res)
	}
}

func TestPatchSurvivesStaleSave(t *testing.T) {
	extSetup(t)
	c := extChange{ID: "a", Source: "변경계약서 1", Expect: map[string]any{"amount": float64(1000), "endDate": "2026-12-30"}, Set: map[string]any{"amount": float64(900), "endDate": "2027-01-30"}, Note: "줄"}
	if _, err := applyExt([]extChange{c}); err != nil {
		t.Fatal(err)
	}
	// 화면이 옛 데이터(완수일은 사용자가 고침)를 저장
	stale := strings.Replace(extDoc, "2026-12-30", "2027-05-05", 1)
	out := mergeExt([]byte(stale))
	x := readItem(t, out, "a")
	if x["amount"] != float64(900) || x["endDate"] != "2027-05-05" || x["note"] != "메모\n줄" || len(extWaiting) != 1 {
		t.Fatalf("%+v", x)
	}
	// 화면이 새 데이터를 받아 간 뒤에는 더 끼어들지 않는다
	again := strings.Replace(string(out), `"amount": 900`, `"amount": 700`, 1)
	if x = readItem(t, mergeExt([]byte(again)), "a"); x["amount"] != float64(700) || len(extWaiting) != 0 {
		t.Fatalf("사용자 수정을 덮음: %+v %d", x, len(extWaiting))
	}
}
