package main

import (
	"regexp"
	"strings"
	"time"
)

// 준공·검수 공문으로 계약이 끝났는지 본다. 이름이 비슷한 다른 계약, 기성, 일부 납품을
// 완료로 보지 않도록 이름·차수·계약금액이 모두 맞는 최종 공문만 근거로 쓴다.

type doneInfo struct {
	Doc  string `json:"doc"`  // 2026-14528
	Text string `json:"text"` // 공문 제목
	Date string `json:"date"` // 준공·완수·납품일
	Note string `json:"note"` // 메모에 남길 줄
}

var (
	reDoneDoc = regexp.MustCompile(`준공검사 ?(?:결과|조서)|검수조서|완수정산|준공정산|종결`)
	reNotDone = regexp.MustCompile(`기성|정산 ?검토|검토 ?보고|계획|연장|중지|총차`)
	rePartial = regexp.MustCompile(`\d+회`)
	rePaidNow = regexp.MustCompile(`금회 ?지급액\s*[:：]?\s*금?\s*([\d,]+)`)
	reDoneDay = regexp.MustCompile(`(?:준 ?공 ?일|완 ?수 ?일|납 ?품 ?일)\s*[:：]?\s*(\d{4})\. ?(\d{1,2})\. ?(\d{1,2})`)
	reChasu   = regexp.MustCompile(`\d+차`)
	reSpaces  = regexp.MustCompile(`\s+`)
)

// 이름에 적힌 차수들. "(장기계속)"만 있는 나라장터 차수 계약은 1차다
func chasu(name, phase string) string {
	all := reChasu.FindAllString(name, -1)
	if len(all) == 0 && strings.HasSuffix(phase, "차") {
		return phase
	}
	return strings.Join(all, " ")
}

// 최종 준공·검수 공문만 모은 목록. 본문은 원래 reg에서 읽는다
func (r *register) finals() *register {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done == nil {
		r.done = &register{}
		for _, d := range r.docs {
			if reDoneDoc.MatchString(d.Title) && !reNotDone.MatchString(d.Title) && (!rePartial.MatchString(d.Title) || strings.Contains(d.Title, "종결")) {
				r.done.docs = append(r.done.docs, d)
			}
		}
	}
	return r.done
}

// amounts는 대장·나라장터의 계약금액(관급은 물품대금). 하나라도 공문에 있어야 한다
func findDone(reg *register, name, phase, school string, amounts ...int64) *doneInfo {
	if reg == nil || phase == "총괄" {
		return nil
	}
	nth := chasu(name, phase)
	docs := reg.finals().find(name, school, 0.75, func(d *regDoc) bool { return chasu(d.Title, "") == nth }, 12)
	for _, d := range docs {
		t := reSpaces.ReplaceAllString(reg.body(d), " ")
		hit := false
		for _, a := range amounts {
			if a <= 0 || !containsMoney(t, a) {
				continue
			}
			if m := rePaidNow.FindStringSubmatch(t); m != nil && g2bInt(m[1]) != a { // 나눠 낸 것 중 일부
				continue
			}
			hit = true
		}
		if !hit {
			continue
		}
		out := &doneInfo{Doc: d.label(), Text: d.Title}
		if m := reDoneDay.FindStringSubmatch(t); m != nil {
			out.Date = m[1] + "." + m[2] + "." + m[3]
		}
		out.Note = "[완료 " + time.Now().Format("2006.01.02") + "(공문 " + d.label() + ")] " + d.Title
		if out.Date != "" {
			out.Note += " · " + out.Date
		}
		return out
	}
	return nil
}

// 1,000,000이 11,000,000의 일부로 걸리지 않게 숫자 전체로 견준다
func containsMoney(text string, n int64) bool {
	for _, v := range moneys(text) {
		if v == n {
			return true
		}
	}
	return false
}
