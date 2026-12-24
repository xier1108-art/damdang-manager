package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 지어낸 학교·사람·금액으로 만든 작은 문서등록대장
func regSetup(t *testing.T) (*peopleFile, *register) {
	t.Helper()
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "_본문텍스트", "1-2000"), 0o755)
	y := time.Now().Format("2006")
	csv := "\ufeff연도,문서번호,하위폴더,파일명\n"
	add := func(no, head, title, body string) {
		csv += y + "," + no + ",1-2000,\"(가나과-" + no + " (본문)" + head + ") " + title + ".odt\"\n"
		os.WriteFile(filepath.Join(root, "_본문텍스트", "1-2000", no+".txt"), []byte(body), 0o644)
	}
	add("10", "", "공사 집행 및 계약요청(서울가람초 증축 전기공사)", "전화 02-000-1002 /전송 / x@y.kr")
	add("11", "", "관급자재 구매 및 계약요청[서울가람초 증축 관급자재(철근) 구매]", "old@sen.go.kr")
	add("12", "", "물품검사검수조서(1회)[서울가람초 증축 관급자재(철근 1차) 구매]", "전화 02-000-1001 / me@sen.go.kr")
	add("13", "", "용역 집행 및 계약요청(서울나래초 외 4교 재해예방 기술지도 용역)", "전화 02-000-1002")
	add("14", "", "[결재취소] 물품검사검수조서[서울가람초 증축 관급자재(철근) 구매]", "old@sen.go.kr")
	add("20", " 다라과", "[변경계약서]서울가람초 증축공사(철근 1차)[단가변동]", "품 대\n10,000,000\n12,000,000\n변경사유: 단가 인상\n접수 가나과-20 ( 2026. 3. 4. )")
	if err := os.WriteFile(filepath.Join(root, "파일목록.csv"), []byte(csv), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := loadRegister(root)
	if err != nil || len(reg.docs) != 6-1 {
		t.Fatalf("%v %+v", err, reg)
	}
	return &peopleFile{Me: "나", People: []person{{Name: "나", Job: "건축", IDs: []string{"me", "1001"}, Schools: []string{"다솔초"}}, {Name: "전", Job: "전기", IDs: []string{"1002"}}, {Name: "옛", Job: "건축", IDs: []string{"old"}}}}, reg
}

func TestAssignManager(t *testing.T) {
	p, reg := regSetup(t)
	for _, c := range []struct{ name, school, who, by string }{
		{"서울가람초 증축 관급자재(철근) 구매", "가람초", "나", "doc"}, // 최근 검수한 사람
		{"(장기1차)서울가람초등학교 증축 전기공사", "가람초", "전", "doc"},
		{"서울가람초 증축 통신공사", "가람초", "전", "guess"},
		{"서울다솔초 증축공사", "다솔초", "나", "guess"},
		{"서울마루초 외 12교 재해예방 기술지도 용역", "*미지정", "", ""}, // 비슷한 다른 묶음 용역
	} {
		if m := p.assign(reg, c.name, c.school); m.Name != c.who || m.By != c.by {
			t.Errorf("%s: %+v", c.name, m)
		}
	}
}

func TestExplainDiff(t *testing.T) {
	_, reg := regSetup(t)
	x := g2bItem{Name: "서울가람초 증축 관급자재(철근 1차) 구매", School: "가람초", Amount: float64(12064800)}
	same := func() dlvrItems { return dlvrItems{ok: true, qtyChanged: true} }
	v, _ := explainDiff(reg, x, g2bDiff{App: 12000000, G2B: 10000000, ord: "00"}, same)
	if v.State != "app" || !strings.Contains(v.Text, "변경 전 금액") || !strings.Contains(v.Why[0], "2026.3.4. 접수") {
		t.Fatalf("%+v", v)
	}
	v, _ = explainDiff(reg, x, g2bDiff{App: 12000000, G2B: 11000000, ord: "01"}, same)
	if v.State != "app" || !strings.Contains(v.Text, "단가 인상분 1,000,000원") {
		t.Fatalf("%+v", v)
	}
	if v, _ = explainDiff(reg, x, g2bDiff{App: 10000000, G2B: 12000000, ord: "01"}, same); v.State != "g2b" {
		t.Fatalf("%+v", v)
	}
	if v, _ = explainDiff(reg, x, g2bDiff{App: 7000000, G2B: 8000000, ord: "01"}, same); v.State != "check" {
		t.Fatalf("%+v", v)
	}
}

func TestCompareDlvr(t *testing.T) {
	row := func(ord, id, price, qty string) map[string]any {
		return map[string]any{"dlvrReqChgOrd": ord, "prdctIdntNo": id, "prdctUprc": price, "dlvrReqQty": qty}
	}
	if r := compareDlvr([]map[string]any{row("00", "a", "10", "5"), row("01", "a", "10", "4")}); !r.ok || !r.qtyChanged || r.priceChanged {
		t.Fatalf("%+v", r)
	}
	if r := compareDlvr([]map[string]any{row("00", "a", "10", "5"), row("01", "a", "12", "5")}); !r.priceChanged {
		t.Fatalf("%+v", r)
	}
}
