package main

import (
	"strings"
	"testing"
)

func TestFindFee(t *testing.T) {
	_, reg := regSetup(t)
	name := "서울가람초 증축 관급자재(철근 1차) 구매"
	put := func(body string) {
		for _, d := range reg.docs {
			if d.No == 20 {
				reg.text[d.Path] = body
			}
		}
	}
	put("계약금액: 금11,658,000원(조달수수료 62,950원 별도)")
	if f := findFee(reg, name, "가람초", "R26TB00000001", 11658000); f.Est || f.Fee != 62950 {
		t.Fatalf("%+v", f)
	}
	put("품 대\n10,000,000\n12,000,000\n(증)2,000,000\n조달수수료\n54,000\n64,700\n(증)10,700")
	f := findFee(reg, name, "가람초", "", 10000000) // 나라장터가 변경 전이면 변경 후 금액
	if f.Est || f.Goods != 12000000 || f.Fee != 64700 {
		t.Fatalf("%+v", f)
	}
	if n := f.note(); feeOf(n) != 64700 || feeIsEst(n) {
		t.Fatal(n)
	}
	f = findFee(reg, name, "가람초", "", 45254000)
	if n := f.note(); !f.Est || f.Fee != 244370 || feeOf(n) != 244370 || !feeIsEst(n) {
		t.Fatalf("%+v %s", f, n)
	}
}

func TestFillFee(t *testing.T) {
	doc := feeInfo{Goods: 1000000, Fee: 5400, Why: "계약서"}
	run := func(amount float64, note string, f feeInfo) *g2bUpdate {
		u := &g2bUpdate{Fields: map[string]any{}, feeGoods: 1000000}
		fillFee(u, g2bItem{Amount: amount, Note: note}, f)
		return u
	}
	if u := run(1000000, "", doc); u.Fields["amount"] != int64(1005400) || feeOf(u.NoteAdd) != 5400 {
		t.Fatalf("%+v", u)
	}
	if u := run(1005400, "", doc); u.Fields["amount"] != nil || !strings.Contains(u.Fields["note"].(string), "5,400") {
		t.Fatalf("%+v", u)
	}
	if u := run(3000000, "", doc); len(u.Fields) != 0 {
		t.Fatalf("%+v", u)
	}
	if u := run(1005000, "예상 조달수수료 5,000", doc); u.Fields["amount"] != int64(1005400) {
		t.Fatalf("%+v", u)
	}
}

func TestShopByNote(t *testing.T) {
	x := g2bItem{ID: "a", Category: "관급자재", Name: "가람초 관급자재(레미콘)", Contractor: "참여업체 (111-11-11111)", Amount: float64(1005400), Note: "수수료 5,400 (납품요구번호 R26TB00000009)"}
	r := g2bRow{Kind: "관급자재", Base: "R26TB00000009", Ord: "00", Name: "가람초 관급자재(레미콘)", Amount: 1000000, Biznos: []string{"2222222222"}}
	ups, rel := matchG2B([]g2bItem{x}, nil, []g2bRow{r}, []string{"가람초"})
	if len(rel) != 0 || len(ups) != 1 || ups[0].Fields["no"] != "R26TB00000009-00" {
		t.Fatalf("%+v %+v", ups, rel)
	}
}
