package main

import "testing"

func TestContractsToolSchema(t *testing.T) {
	ctx := aiContext{Mode: "new", Categories: []string{"공사"}, Contracts: []map[string]any{{"id": "a1"}}}
	if toolOf(ctx)["name"] != "fill_contracts" || toolOf(aiContext{Mode: "update"})["name"] != "fill_contract" {
		t.Fatal("모드별 도구가 맞지 않음")
	}
	p := contractsTool(ctx)["input_schema"].(map[string]any)["properties"].(map[string]any)
	up := p["updates"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	if _, ok := up["note"]; ok {
		t.Error("갱신 항목은 특이사항 대신 changeNote")
	}
	if up["id"].(map[string]any)["enum"].([]string)[0] != "a1" {
		t.Error("id는 대장 계약 중에서만")
	}
	if _, ok := up["school"].(map[string]any)["enum"]; ok {
		t.Error("school은 목록에 없는 학교도 받을 수 있게 enum이 아니어야 함")
	}
	req := p["contracts"].(map[string]any)["items"].(map[string]any)["required"].([]string)
	if req[0] != "files" || !contains(req, "title") {
		t.Errorf("새 계약 필수 칸: %v", req)
	}
}
