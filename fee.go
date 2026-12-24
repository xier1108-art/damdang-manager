package main

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// 관급자재 조달수수료. 나라장터 응답에는 없어서 재정지원과 계약서·변경계약서 공문에서 읽고,
// 공문이 없으면 요율(물품대금의 0.54%, 10원 미만 버림)로 계산해 "예상"으로 표시한다.

type feeInfo struct {
	Goods int64 // 물품대금. 변경계약서가 나라장터보다 앞서 있으면 변경 후 금액
	Fee   int64
	Est   bool
	Why   string
}

func estFee(goods int64) int64 { return goods * 54 / 100000 * 10 }

var (
	reFeeTable = regexp.MustCompile(`품\s*대(?:금)?\s+([\d,]{5,})\s+([\d,]{5,})\s(?s:.{0,200}?)수수료\s+([\d,]+)\s+([\d,]+)`)
	reFeeEst   = regexp.MustCompile(`예상 ?(?:조달)?수수료\s*[\d,]+$`)
)

// 물품대금 바로 뒤에 적힌 수수료(금○○원(조달수수료 ○○원 별도) 등). 비율이 수수료답지 않으면 아니다
func feeBeside(list []int64, goods int64) (int64, bool) {
	for i := 0; i+1 < len(list); i++ {
		if f := list[i+1]; list[i] == goods && f*1000 >= goods*3 && f*1000 <= goods*11 {
			return f, true
		}
	}
	return 0, false
}

// base는 납품요구번호, goods는 나라장터 물품대금
func findFee(reg *register, name, school, base string, goods int64) feeInfo {
	out := feeInfo{Goods: goods, Fee: estFee(goods), Est: true, Why: "계약서 공문을 찾지 못해 요율 0.54%로 계산"}
	if reg == nil || goods <= 0 {
		return out
	}
	docs := reg.find(name, school, 0.5, func(d *regDoc) bool { return d.From != "" && strings.Contains(d.Title, "계약서") }, 40)
	for i := len(docs) - 1; i >= 0; i-- { // 오래된 것부터 변경을 따라간다
		d := docs[i]
		t := reg.body(d)
		why := "계약서 공문 " + d.label()
		hit := false
		for _, m := range reFeeTable.FindAllStringSubmatchIndex(t, -1) {
			at := func(k int) int64 { return g2bInt(t[m[2*k]:m[2*k+1]]) }
			head := t[max(0, m[0]-120):m[0]]
			if at(1) == out.Goods || at(2) == out.Goods || base != "" && strings.Contains(head, base) {
				out, hit = feeInfo{Goods: at(2), Fee: at(4), Why: "변경계약서 " + d.label()}, true
				break
			}
		}
		if hit {
			continue
		}
		if f, ok := feeBeside(moneys(t), out.Goods); ok {
			out.Fee, out.Est, out.Why = f, false, why
		}
	}
	return out
}

func (f feeInfo) label() string {
	if f.Est {
		return "예상 조달수수료"
	}
	return "조달수수료"
}

// 메모에 남길 줄. 다음 대조 때 feeOf가 마지막 수수료를 읽는다
func (f feeInfo) note() string {
	return fmt.Sprintf("물품대금 %s / %s %s / 합계 %s · %s", won(f.Goods), f.label(), won(f.Fee), won(f.Goods+f.Fee), f.Why)
}

// 메모의 마지막 수수료가 예상값인지
func feeIsEst(note string) bool {
	all := reFee.FindAllStringIndex(note, -1)
	return len(all) > 0 && reFeeEst.MatchString(strings.TrimSpace(note[:all[len(all)-1][1]]))
}

// 수수료가 빠졌거나 예상값인 관급 계약에 넣을 금액과 메모
func fillFee(u *g2bUpdate, x g2bItem, f feeInfo) {
	amt, old := g2bInt(x.Amount), feeOf(x.Note)
	if old > 0 && f.Est {
		return
	}
	line := "[수수료 " + time.Now().Format("2006.01.02") + "] " + f.note()
	if total := f.Goods + f.Fee; total != amt {
		if old == 0 && amt != u.feeGoods && amt != f.Goods { // 수수료 말고도 다르다
			return
		}
		u.Fields["amount"], u.NoteAdd = total, line
	} else {
		u.Fields["note"] = strings.TrimSpace(x.Note + "\n" + line)
	}
	u.Diff = nil
	u.Review = append(u.Review, f.note())
}
