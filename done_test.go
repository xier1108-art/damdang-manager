package main

import "testing"

func TestFindDone(t *testing.T) {
	reg := &register{text: map[string]string{}}
	add := func(no int, title, body string) {
		d := &regDoc{Year: 2026, No: no, Path: title, Title: title, flat: flatName(title)}
		d.keys, d.grams = nameKeys(d.flat), grams(d.flat)
		reg.docs = append(reg.docs, d)
		reg.text[title] = body
	}
	add(9, "용역기성검사조서[(장기2차)서울가람초 증축 감리용역]", "계약금액 금2,000,000원")
	add(8, "용역검수조서[(장기1차)서울가람초 증축 감리용역]", "계약금액 금1,000,000원 완수일 2026. 3. 4.")
	add(7, "물품검사검수조서(2회)[서울가람초 증축 관급자재(철근) 구매]", "계약금액 금5,000,000원")
	add(6, "물품검사검수조서[서울가람초 증축 관급자재(타일) 구매]", "계약금액 금3,000,000원(금회 지급액: 1,000,000원)")
	add(5, "용역검수조서(가람초 교사동 구조설계 검토용역)", "계약금액 금700,000원")
	for _, c := range []struct {
		name, phase string
		amount      int64
		doc         string
	}{
		{"(장기계속)서울가람초등학교 증축 감리용역", "1차", 1000000, "2026-8"},
		{"(장기1차)서울가람초 증축 감리용역", "1차", 11000000, ""}, // 금액이 다르다
		{"(장기2차)서울가람초 증축 감리용역", "2차", 2000000, ""},  // 기성
		{"서울가람초 증축 감리용역", "총괄", 1000000, ""},
		{"서울가람초 증축 관급자재(철근) 구매", "단일", 5000000, ""}, // 회차 검수
		{"서울가람초 증축 관급자재(타일) 구매", "단일", 3000000, ""}, // 일부 지급
		{"가람초 교사동 구조설계 검토용역", "단일", 700000, "2026-5"},
	} {
		got := ""
		if d := findDone(reg, c.name, c.phase, "가람초", c.amount); d != nil {
			got = d.Doc
		}
		if got != c.doc {
			t.Errorf("%s: %q", c.name, got)
		}
	}
	if d := findDone(reg, "(장기1차)서울가람초 증축 감리용역", "1차", "가람초", 1000000); d.Date != "2026.3.4" {
		t.Fatalf("%+v", d)
	}
}
