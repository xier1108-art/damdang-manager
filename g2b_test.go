package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func one(t *testing.T, x g2bItem, c, d []g2bRow) *g2bUpdate {
	t.Helper()
	u, _ := matchG2B([]g2bItem{x}, c, d, nil)
	if len(u) == 0 {
		return nil
	}
	return &u[0]
}

func TestG2BMatchByNumber(t *testing.T) {
	x := g2bItem{ID: "a", Category: "공사", Phase: "단일", No: "R26TA00000003-00", Amount: float64(46480000), ContractDate: "2026-06-24", StartDate: "2026-07-16", EndDate: "2026-08-12"}
	r := g2bRow{Kind: "공사", Base: "R26TA00000003", Ord: "01", Date: "2026-09-01", Amount: 46238000, Total: 46238000, Start: "2026-07-16", End: "2026-08-12"}
	u := one(t, x, []g2bRow{r}, nil)
	if u == nil || u.Fields["no"] != "R26TA00000003-01" || u.Fields["amount"] != int64(46238000) || len(u.Fields) != 2 {
		t.Fatalf("변경 차수 반영: %+v", u)
	}
	x.ContractDate = "" // 변경계약일은 최초 계약일이 아니다
	if u = one(t, x, []g2bRow{r}, nil); u.Fields["contractDate"] != nil {
		t.Fatal("변경계약일을 계약일로 제안함")
	}
	x.No = "R26TA00000003-02" // 대장이 더 최신
	if u = one(t, x, []g2bRow{r}, nil); u != nil {
		t.Fatalf("옛 차수로 되돌림: %+v", u)
	}
}

func TestG2BMatchWithoutNumber(t *testing.T) {
	pid := "p"
	items := []g2bItem{
		{ID: "p", Category: "공사", Phase: "총괄", Name: "(장기계속)서울가람초 통합형 시설개선공사(총차)", Contractor: "가나건설 대표 홍길동 (111-22-33333)", Amount: float64(100)},
		{ID: "c", Category: "공사", Phase: "2차", Name: "(장기계속)서울가람초 통합형 시설개선공사(2차)", ParentID: &pid, Amount: float64(50), ContractDate: "2026-02-13"},
	}
	r := g2bRow{Kind: "공사", Base: "R26TA1", Ord: "00", Name: "(장기2차)서울가람초등학교 통합형 시설개선공사", Biznos: []string{"1112233333"}, Date: "2026-12-03", Amount: 50, Total: 120}
	u, _ := matchG2B(items, []g2bRow{r}, nil, nil)
	if len(u) != 2 || u[0].ID != "c" || u[0].Fields["no"] != "R26TA1-00" || u[1].Fields["amount"] != int64(120) {
		t.Fatalf("차수·총괄: %+v", u)
	}
	r1 := r
	r1.Name = "(장기계속)서울가람초 통합형 시설개선공사" // 1차라 2차 항목과 맞으면 안 됨
	if u, _ = matchG2B(items, []g2bRow{r1}, nil, nil); len(u) != 0 {
		t.Fatalf("다른 차수와 맞춤: %+v", u)
	}
	r2 := r
	r2.Base = "R26TA2"
	if u, _ = matchG2B(items, []g2bRow{r, r2}, nil, nil); len(u) != 0 {
		t.Fatalf("후보가 둘인데 맞춤: %+v", u)
	}
}

func TestG2BShop(t *testing.T) {
	x := g2bItem{ID: "a", Category: "관급자재", Contractor: "다라철강 (222-33-44444)", Amount: float64(201080000), Note: "수수료 1,080,000", ContractDate: "2026-05-29"}
	r := g2bRow{Kind: "관급자재", Base: "R26TB00000001", Ord: "00", Biznos: []string{"2223344444"}, Amount: 200000000, Date: "2026-05-29", End: "2027-03-31"}
	u := one(t, x, nil, []g2bRow{r})
	if u == nil || u.Fields["no"] != "R26TB00000001-00" || u.Fields["endDate"] != "2027-03-31" || u.Fields["amount"] != nil {
		t.Fatalf("수수료 뺀 물품대금으로 맞춤: %+v", u)
	}
	x.No, x.EndDate = "R26TB00000001-00", "2027-03-31"
	if u = one(t, x, nil, []g2bRow{r}); u != nil {
		t.Fatalf("같은데 제안: %+v", u)
	}
	r.Ord, r.Amount = "01", 150000000
	u = one(t, x, nil, []g2bRow{r})
	if u == nil || u.Fields["amount"] != nil || !strings.Contains(strings.Join(u.Review, " "), "200,000,000원(수수료 제외) / 나라장터 150,000,000원") {
		t.Fatalf("금액은 안내만: %+v", u)
	}
}

func TestG2BShopByName(t *testing.T) {
	x := g2bItem{ID: "a", Category: "관급자재", Name: "서울나래초 그린스마트 증개축 관급자재(레미콘 2차) 2·3순위 - 마바레미콘", Contractor: "마바레미콘 (333-44-55555)", Amount: float64(1000), Note: "수수료 100"}
	r := g2bRow{Base: "R26TB00000002", Ord: "01", Name: "서울나래초 그린스마트 증개축 관급자재(레미콘 2차) 2, 3순위 물량 구매", Biznos: []string{"3334455555"}, Amount: 800}
	u := one(t, x, nil, []g2bRow{r})
	if u == nil || u.Fields["no"] != "R26TB00000002-01" || u.Fields["amount"] != nil || len(u.Review) != 3 {
		t.Fatalf("변경된 납품요구: %+v", u)
	}
	x.No = "0023B0839-00" // 단가계약번호는 그대로
	if u = one(t, x, nil, []g2bRow{r}); u == nil || u.Fields["no"] != nil {
		t.Fatalf("단가계약번호를 덮음: %+v", u)
	}
}

func TestFeeOf(t *testing.T) {
	for note, want := range map[string]int64{
		"물품 1\n수수료 1,080,000": 1080000,
		"수수료 27,540\n[완료] 조달수수료 별도\n[변경] 수수료 27,540→20,260) · 감액": 20260,
		"없음": 0,
	} {
		if got := feeOf(note); got != want {
			t.Errorf("%q: %d, want %d", note, got, want)
		}
	}
}

func TestG2BRelated(t *testing.T) {
	rows := []g2bRow{
		{Kind: "공사", Base: "A", Ord: "00", Name: "서울나래초등학교 전기공사", Date: "2026-12-01"},
		{Kind: "공사", Base: "B", Ord: "00", Name: "서울다른초 공사", Date: "2026-12-02"},
		{Kind: "공사", Base: "C", Ord: "01", Name: "다솔초 공사", Date: "2026-12-03"},
	}
	_, rel := matchG2B([]g2bItem{{ID: "x", No: "C-00", Category: "공사"}}, rows, nil, []string{"나래초", "다솔초", "*미지정"})
	if len(rel) != 1 || rel[0].Key != "A-00" || rel[0].School != "나래초" {
		t.Fatalf("%+v", rel)
	}
}

func TestG2BFetch(t *testing.T) {
	old := g2bBase
	defer func() { g2bBase = old }()
	mode := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if mode == "key" {
			fmt.Fprint(w, `<OpenAPI_ServiceResponse><cmmMsgHeader><returnReasonCode>30</returnReasonCode></cmmMsgHeader></OpenAPI_ServiceResponse>`)
			return
		}
		if !strings.Contains(r.URL.Path, "Cnstwk") || q.Get("inqryBgnDate") != "20261201" {
			fmt.Fprint(w, `{"response":{"header":{"resultCode":"00"},"body":{"totalCount":0,"items":""}}}`)
			return
		}
		if q.Get("inqryEndDate") != "20261207" {
			t.Errorf("7일 분할 아님: %s", q.Get("inqryEndDate"))
		}
		row := func(no, inst string) string {
			return fmt.Sprintf(`{"dcsnCntrctNo":%q,"cnstwkNm":"공사","cntrctInsttNm":%q,"thtmCntrctAmt":"10","corpList":"[1^주계약업체^공동^가^김^대한민국^70^가^^1111111111],[2^공동^분담^나^이^대한민국^30^나^^2222222222]"}`, no, inst)
		}
		items := row("R26TA000000100", "기관") + "," + row("R26TA000000200", "기관 학교")
		if q.Get("pageNo") == "2" {
			items = row("R26TA000000101", "기관")
		}
		fmt.Fprintf(w, `{"response":{"header":{"resultCode":"00"},"body":{"totalCount":3,"items":[%s]}}}`, items)
	}))
	defer srv.Close()
	g2bBase = srv.URL + "/"
	b, e := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	res, err := fetchG2B(context.Background(), srv.Client(), "SECRET", "기관", b, e)
	if err != nil || len(res.rows) != 1 || res.rows[0].no() != "R26TA0000001-01" || res.calls != 8 {
		t.Fatalf("쪽·차수·기관 거르기: %+v %v", res, err)
	}
	if want := "(대표) 가 대표 김 (111-11-11111)\n(분담) 나 대표 이 (222-22-22222)"; res.rows[0].Contractor != want {
		t.Fatalf("계약자 표기: %q", res.rows[0].Contractor)
	}
	mode = "key"
	if _, err = fetchG2B(context.Background(), srv.Client(), "SECRET", "기관", b, e); err == nil || !strings.Contains(err.Error(), "등록되지 않은") {
		t.Fatalf("키 오류: %v", err)
	}
	srv.Close()
	_, err = fetchG2B(context.Background(), &http.Client{Timeout: time.Second}, "SECRET", "기관", b, b)
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("키가 샘: %v", err)
	}
}
