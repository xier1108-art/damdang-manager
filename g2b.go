package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 나라장터(조달청 OpenAPI) 계약·납품요구를 받아 대장과 대조한다. 대장은 고치지 않고 제안만 돌려준다.

const defaultG2BInst = "서울특별시교육청 서울특별시서부교육지원청" // 앞부분을 빼면 오류 없이 0건이 온다

var g2bBase = "https://apis.data.go.kr/1230000/"

type g2bKind struct {
	name, path string
	days       int // 1회 조회기간 상한
}

var g2bKinds = []g2bKind{
	{"공사", "ao/CntrctInfoService/getCntrctInfoListCnstwkPPSSrch", 7},
	{"용역", "ao/CntrctInfoService/getCntrctInfoListServcPPSSrch", 7},
	{"관급자재", "at/ShoppingMallPrdctInfoService/getDlvrReqInfoList", 28},
}

// 대장 계약 중 대조에 쓰는 칸
type g2bItem struct {
	ID           string  `json:"id"`
	School       string  `json:"school"`
	Category     string  `json:"category"`
	Phase        string  `json:"phase"`
	Name         string  `json:"name"`
	No           string  `json:"no"`
	Contractor   string  `json:"contractor"`
	Amount       any     `json:"amount"`
	ContractDate string  `json:"contractDate"`
	StartDate    string  `json:"startDate"`
	EndDate      string  `json:"endDate"`
	Note         string  `json:"note"`
	ParentID     *string `json:"parentId"`
	Status       string  `json:"status"`
}

// 나라장터 한 건(최종 차수)
type g2bRow struct {
	Kind, Base, Ord, Name, Contractor, Method, URL string
	Biznos                                         []string
	Date, Start, End, TotalEnd                     string
	Amount, Total                                  int64
}

func (r g2bRow) no() string { return r.Base + "-" + r.Ord }

type g2bUpdate struct {
	ID      string         `json:"id"`
	Fields  map[string]any `json:"fields"`
	Review  []string       `json:"review"`
	URL     string         `json:"url"`
	Name    string         `json:"name"`
	No      string         `json:"no"`
	Diff    *g2bDiff       `json:"diff,omitempty"` // 관급 물품대금이 다를 때
	Verdict *g2bVerdict    `json:"verdict,omitempty"`
	NoteAdd string         `json:"noteAdd,omitempty"` // 금액을 적용할 때 메모에 덧붙일 줄
	Done    *doneInfo      `json:"done,omitempty"`    // 준공·검수 공문이 있어 완료로 제안할 때

	feeGoods int64 // 수수료를 채우거나 확정해야 하는 관급: 나라장터 물품대금
}

type g2bRelated struct {
	Key          string    `json:"key"`
	Kind         string    `json:"kind"`
	School       string    `json:"school"`
	Name         string    `json:"name"`
	No           string    `json:"no"`
	Contractor   string    `json:"contractor"`
	Amount       int64     `json:"amount"` // 관급자재는 수수료 포함
	Goods        int64     `json:"goods"`
	Fee          int64     `json:"fee"`
	FeeEst       bool      `json:"feeEst"`
	FeeNote      string    `json:"feeNote"`
	Done         *doneInfo `json:"done,omitempty"`
	ContractDate string    `json:"contractDate"`
	StartDate    string    `json:"startDate"`
	EndDate      string    `json:"endDate"`
	Method       string    `json:"method"`
	URL          string    `json:"url"`
	Manager      string    `json:"manager"`
	Job          string    `json:"job"`
	By           string    `json:"by"`
	Why          string    `json:"why"`
}

// ---------- 받기 ----------

type g2bFatal struct{ msg string } // 계속해도 소용없는 오류(키·한도)

func (e g2bFatal) Error() string { return e.msg }

var (
	reG2BKey    = regexp.MustCompile(`(?i)(servicekey=)[^&\s"']+`)
	reG2BReason = regexp.MustCompile(`<(?:returnReasonCode|resultCode)>(\d+)<`)
)

func g2bCodeErr(code, msg string) error {
	switch code {
	case "20":
		return g2bFatal{"나라장터 조회 권한이 없습니다. data.go.kr에서 '나라장터 계약정보서비스'와 '나라장터쇼핑몰 품목정보 서비스' 활용신청을 확인하세요"}
	case "22":
		return g2bFatal{"오늘 나라장터 조회 한도를 다 썼습니다. 내일 다시 확인하세요"}
	case "30":
		return g2bFatal{"등록되지 않은 나라장터 인증키입니다. 설정에서 키를 확인하세요"}
	case "31":
		return g2bFatal{"나라장터 인증키 기한이 지났습니다. data.go.kr에서 연장하세요"}
	}
	return fmt.Errorf("조달청 오류 %s %s", code, msg)
}

func g2bPage(ctx context.Context, c *http.Client, key, path string, q url.Values, page int) ([]map[string]any, int, error) {
	v := url.Values{}
	for k, x := range q {
		v[k] = x
	}
	v.Set("ServiceKey", key)
	v.Set("type", "json")
	v.Set("numOfRows", "100")
	v.Set("pageNo", strconv.Itoa(page))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g2bBase+path+"?"+v.Encode(), nil)
	if err != nil {
		return nil, 0, errors.New("주소를 만들지 못했습니다")
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, 0, errors.New(reG2BKey.ReplaceAllString(err.Error(), "${1}***")) // 주소에 든 키를 가린다
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, 0, err
	}
	if m := reG2BReason.FindSubmatch(b); m != nil {
		return nil, 0, g2bCodeErr(string(m[1]), "")
	}
	if err := blockedPage(b); err != nil {
		return nil, 0, err
	}
	type header struct {
		Code string `json:"resultCode"`
		Msg  string `json:"resultMsg"`
	}
	var out map[string]struct {
		Header header `json:"header"`
		Body   struct {
			Total any             `json:"totalCount"`
			Items json.RawMessage `json:"items"`
		} `json:"body"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, 0, fmt.Errorf("응답을 읽지 못했습니다(HTTP %d)", resp.StatusCode)
	}
	r, ok := out["response"]
	if !ok {
		for _, e := range out {
			return nil, 0, g2bCodeErr(e.Header.Code, e.Header.Msg)
		}
		return nil, 0, errors.New("응답이 비었습니다")
	}
	if r.Header.Code == "03" {
		return nil, 0, nil
	}
	if r.Header.Code != "00" {
		return nil, 0, g2bCodeErr(r.Header.Code, r.Header.Msg)
	}
	return g2bItems(r.Body.Items), int(g2bInt(r.Body.Total)), nil
}

// items는 배열, {"item":[…]}, {"item":{…}}, "" 중 하나로 온다
func g2bItems(raw json.RawMessage) []map[string]any {
	var list []map[string]any
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	var wrap struct {
		Item json.RawMessage `json:"item"`
	}
	if json.Unmarshal(raw, &wrap) != nil || len(wrap.Item) == 0 {
		return nil
	}
	if json.Unmarshal(wrap.Item, &list) == nil {
		return list
	}
	var one map[string]any
	if json.Unmarshal(wrap.Item, &one) == nil && one != nil {
		return []map[string]any{one}
	}
	return nil
}

type g2bSpan struct {
	kind     g2bKind
	bgn, end string
}

func g2bSpans(bgn, end time.Time) []g2bSpan {
	var out []g2bSpan
	for _, k := range g2bKinds {
		for d := bgn; !d.After(end); d = d.AddDate(0, 0, k.days) {
			e := d.AddDate(0, 0, k.days-1)
			if e.After(end) {
				e = end
			}
			out = append(out, g2bSpan{k, d.Format("20060102"), e.Format("20060102")})
		}
	}
	return out
}

type g2bResult struct {
	rows   []g2bRow
	calls  int
	failed []string
}

func fetchG2B(ctx context.Context, c *http.Client, key, inst string, bgn, end time.Time) (g2bResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		res   g2bResult
		fatal error
		lock  sync.Mutex
		wg    sync.WaitGroup
	)
	spans := g2bSpans(bgn, end)
	slot := make(chan struct{}, 4)
	for _, sp := range spans {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slot <- struct{}{}
			defer func() { <-slot }()
			q := url.Values{"inqryDiv": {"1"}, "inqryBgnDate": {sp.bgn}, "inqryEndDate": {sp.end}}
			if sp.kind.name == "관급자재" {
				q.Set("dminsttNm", inst)
			} else {
				q.Set("insttDivCd", "1")
				q.Set("insttNm", inst)
			}
			var rows []g2bRow
			var err error
			for try := 0; try < 2 && ctx.Err() == nil; try++ {
				rows, err = nil, nil
				got := 0
				for page := 1; ; page++ {
					var items []map[string]any
					var total int
					items, total, err = g2bPage(ctx, c, key, sp.kind.path, q, page)
					lock.Lock()
					res.calls++
					lock.Unlock()
					if err != nil {
						break
					}
					got += len(items)
					for _, m := range items {
						if r, ok := parseG2BRow(sp.kind.name, inst, m); ok {
							rows = append(rows, r)
						}
					}
					if len(items) == 0 || got >= total {
						break
					}
				}
				if err == nil {
					break
				}
				var f g2bFatal
				if errors.As(err, &f) {
					break
				}
				time.Sleep(700 * time.Millisecond)
			}
			lock.Lock()
			defer lock.Unlock()
			if err != nil {
				var f g2bFatal
				if errors.As(err, &f) {
					if fatal == nil {
						fatal = err
					}
					cancel()
					return
				}
				res.failed = append(res.failed, fmt.Sprintf("%s %s~%s: %s", sp.kind.name, sp.bgn, sp.end, err))
				return // 반만 받은 구간은 쓰지 않는다
			}
			res.rows = append(res.rows, rows...)
		}()
	}
	wg.Wait()
	if fatal != nil {
		return res, fatal
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if len(res.failed) == len(spans) {
		return res, errors.New("나라장터에서 하나도 받지 못했습니다: " + res.failed[0])
	}
	sort.Strings(res.failed)
	res.rows = latestG2B(res.rows)
	return res, nil
}

func g2bStr(m map[string]any, k string) string {
	switch v := m[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

func g2bInt(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case string:
		f, _ := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(x), ",", ""), 64)
		return int64(f)
	}
	return 0
}

var reDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

func g2bDate(s string) string {
	if reDate.MatchString(s) {
		return s
	}
	return "" // "--" 등
}

func bizFmt(s string) string {
	if len(s) == 10 {
		return s[:3] + "-" + s[3:5] + "-" + s[5:]
	}
	return s
}

func parseG2BRow(kind, inst string, m map[string]any) (g2bRow, bool) {
	r := g2bRow{Kind: kind}
	if kind == "관급자재" {
		if g2bStr(m, "dminsttNm") != inst { // 앞부분 일치라 산하 학교 것도 온다
			return r, false
		}
		r.Base, r.Ord, r.Name = g2bStr(m, "dlvrReqNo"), g2bStr(m, "dlvrReqChgOrd"), g2bStr(m, "dlvrReqNm")
		r.Date, r.End = g2bDate(g2bStr(m, "dlvrReqRcptDate")), g2bDate(g2bStr(m, "maxDlvrTmlmtDate"))
		r.Amount = g2bInt(m["dlvrReqAmt"])
		biz := g2bStr(m, "corpBizno")
		r.Biznos = []string{biz}
		r.Contractor = fmt.Sprintf("%s (%s)", g2bStr(m, "corpNm"), bizFmt(biz))
		r.Method = g2bStr(m, "cntrctCnclsStleNm")
		return r, r.Base != ""
	}
	no := g2bStr(m, "dcsnCntrctNo")
	if g2bStr(m, "cntrctInsttNm") != inst || len(no) < 4 {
		return r, false
	}
	r.Base, r.Ord = no[:len(no)-2], no[len(no)-2:]
	if r.Name = g2bStr(m, "cnstwkNm"); r.Name == "" {
		r.Name = g2bStr(m, "cntrctNm")
	}
	r.Date, r.Start = g2bDate(g2bStr(m, "cntrctCnclsDate")), g2bDate(g2bStr(m, "cbgnDate"))
	r.End, r.TotalEnd = g2bDate(g2bStr(m, "thtmCcmpltDate")), g2bDate(g2bStr(m, "ttalCcmpltDate"))
	r.Amount, r.Total = g2bInt(m["thtmCntrctAmt"]), g2bInt(m["totCntrctAmt"])
	r.Method, r.URL = g2bStr(m, "cntrctCnclsMthdNm"), g2bStr(m, "cntrctDtlInfoUrl")
	r.Contractor, r.Biznos = g2bCorps(g2bStr(m, "corpList"))
	return r, true
}

// [순번^구분^공동도급방식^업체명^대표자^국적^지분율^채권자^담당^사업자번호],[…] → 대장 표기
func g2bCorps(s string) (string, []string) {
	var lines, biz []string
	parts := strings.Split(strings.Trim(s, "[] "), "],[")
	for i, p := range parts {
		f := strings.Split(p, "^")
		if len(f) < 10 || strings.TrimSpace(f[3]) == "" {
			continue
		}
		line := strings.TrimSpace(f[3])
		if ceo := strings.TrimSpace(f[4]); ceo != "" {
			line += " 대표 " + ceo
		}
		if b := strings.TrimSpace(f[9]); b != "" {
			biz = append(biz, b)
			line += " (" + bizFmt(b) + ")"
		}
		if len(parts) > 1 {
			role := "공동"
			if i == 0 || strings.Contains(f[1], "주계약") {
				role = "대표"
			} else if strings.Contains(f[2], "분담") {
				role = "분담"
			}
			line = "(" + role + ") " + line
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), biz
}

// 변경계약은 같은 번호에 차수만 오른 별도 행 → 번호별 최종 차수만
func latestG2B(rows []g2bRow) []g2bRow {
	best := map[string]g2bRow{}
	for _, r := range rows {
		if o, ok := best[r.Base]; !ok || r.Ord > o.Ord {
			best[r.Base] = r
		}
	}
	out := make([]g2bRow, 0, len(best))
	for _, r := range best {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date > out[j].Date
		}
		return out[i].Base < out[j].Base
	})
	return out
}

// ---------- 대조 ----------

var (
	reG2BPhase = regexp.MustCompile(`\((?:장기계속|총차|장기계속[-, ]*\d+차|장기\d+차|\d+차)\)`)
	reG2BNth   = regexp.MustCompile(`\((?:장기계속|장기)?[-, ]*(\d+차)\)`)
	reG2BMark  = regexp.MustCompile(`[\s()\[\]{}·ㆍ,.\-_/~]`)
	reBizno    = regexp.MustCompile(`\d{3}-\d{2}-\d{5}`)
	reFee      = regexp.MustCompile(`수수료\s*([\d,]+)(?:\s*→\s*([\d,]+))?`)
	reAppNo    = regexp.MustCompile(`^(\S+)-(\d{2})$`)
	reShopNo   = regexp.MustCompile(`^R\d{2}TB\d+-\d{2}$`)
)

func g2bNorm(s string) string {
	s = reG2BPhase.ReplaceAllString(s, "")
	s = strings.NewReplacer("서울", "", "초등학교", "초", "중학교", "중", "고등학교", "고").Replace(s)
	return reG2BMark.ReplaceAllString(s, "")
}

// 납품요구명 비교용: 끝의 " - 업체명"과 구매·물량 표기를 뗀다
func shopNorm(s string) string {
	s, _, _ = strings.Cut(s, " - ")
	return g2bNorm(strings.NewReplacer("구매", "", "물량", "").Replace(s))
}

// 이름에서 차수: (장기2차)·(2차) → 2차, (장기계속)만 있으면 1차
func g2bNth(name string) string {
	if m := reG2BNth.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	if strings.Contains(name, "(장기계속)") {
		return "1차"
	}
	return ""
}

func itemNth(x g2bItem) string {
	if strings.HasSuffix(x.Phase, "차") {
		return x.Phase
	}
	return ""
}

// 메모에는 변경 내역이 뒤로 쌓이므로 마지막 수수료(화살표가 있으면 바뀐 뒤 값)를 쓴다
func feeOf(note string) int64 {
	all := reFee.FindAllStringSubmatch(note, -1)
	if len(all) == 0 {
		return 0
	}
	if m := all[len(all)-1]; m[2] != "" {
		return g2bInt(m[2])
	} else {
		return g2bInt(m[1])
	}
}

func won(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func matchG2B(items []g2bItem, contracts, dlvrs []g2bRow, schools []string) ([]g2bUpdate, []g2bRelated) {
	byID := map[string]g2bItem{}
	appNo := map[string]bool{}
	for _, x := range items {
		byID[x.ID] = x
		if m := reAppNo.FindStringSubmatch(strings.TrimSpace(x.No)); m != nil {
			appNo[m[1]] = true
		}
	}
	index := map[string]*g2bUpdate{}
	var order []string
	upd := func(x g2bItem) *g2bUpdate {
		if u := index[x.ID]; u != nil {
			return u
		}
		u := &g2bUpdate{ID: x.ID, Fields: map[string]any{}, Review: []string{}}
		index[x.ID] = u
		order = append(order, x.ID)
		return u
	}
	used := map[string]bool{}
	newest := map[string]g2bRow{} // 총괄 id → 가장 최근 차수 계약

	for _, x := range items {
		shop := x.Category == "관급자재"
		pool := contracts
		if shop {
			pool = dlvrs
		}
		no := strings.TrimSpace(x.No)
		r, guessed, ok := findG2B(x, byID, no, pool, shop, appNo)
		if !ok {
			continue
		}
		used[r.Base] = true
		appOrd := ""
		if m := reAppNo.FindStringSubmatch(no); m != nil {
			appOrd = m[2]
		}
		if shop && !reShopNo.MatchString(no) {
			appOrd = ""
		}
		if appOrd > r.Ord {
			continue // 조회 기간에 옛 차수만 있음 — 대장이 더 최신
		}
		if x.ParentID != nil && !shop {
			if o, ok := newest[*x.ParentID]; !ok || r.Date > o.Date {
				newest[*x.ParentID] = r
			}
		}
		u := upd(x)
		u.Name, u.No, u.URL = r.Name, r.no(), r.URL
		if no != r.no() && (no == "" || !shop || reShopNo.MatchString(no)) { // 단가계약번호를 적어 둔 칸은 그대로 둔다
			u.Fields["no"] = r.no()
		}
		if r.Ord > "00" && r.Ord != appOrd {
			u.Review = append(u.Review, fmt.Sprintf("변경 %s차 (%s)", r.Ord, r.Date))
		}
		set := func(k, cur, v string) {
			if v != "" && v != cur {
				u.Fields[k] = v
			}
		}
		if r.Ord == "00" && x.ContractDate == "" { // 변경계약일을 최초 계약일로 넣지 않는다
			set("contractDate", "", r.Date)
		}
		amt := g2bInt(x.Amount)
		if shop {
			set("endDate", x.EndDate, r.End)
			if amt > 0 && (feeOf(x.Note) == 0 || feeIsEst(x.Note)) {
				u.feeGoods = r.Amount
			}
			if goods := amt - feeOf(x.Note); goods != r.Amount {
				u.Review = append(u.Review, fmt.Sprintf("물품대금이 다릅니다: 앱 %s원(수수료 제외) / 나라장터 %s원 — 수수료 확인 후 직접 고치세요", won(goods), won(r.Amount)))
				u.Diff = &g2bDiff{App: goods, G2B: r.Amount, no: r.Base, ord: r.Ord}
			}
		} else {
			want, end := r.Amount, r.End
			if x.Phase == "총괄" {
				want, end = r.Total, r.TotalEnd
			}
			if want > 0 && want != amt {
				u.Fields["amount"] = want
			}
			set("startDate", x.StartDate, r.Start)
			set("endDate", x.EndDate, end)
		}
		if guessed != "" && (len(u.Fields) > 0 || len(u.Review) > 0) {
			u.Review = append(u.Review, "계약번호가 없어 "+guessed+" 기준으로 맞췄습니다")
		}
	}
	for _, x := range items { // 총괄: 최근 차수 계약의 총계약금액
		r, ok := newest[x.ID]
		if !ok || strings.TrimSpace(x.No) != "" || r.Total <= 0 || r.Total == g2bInt(x.Amount) {
			continue
		}
		u := upd(x)
		u.Fields["amount"] = r.Total
		u.Review = append(u.Review, "차수 계약의 총계약금액 기준 ("+r.no()+", "+r.Date+")")
		if u.URL == "" {
			u.Name, u.No, u.URL = r.Name, r.no(), r.URL
		}
	}
	updates := []g2bUpdate{}
	for _, id := range order {
		if u := index[id]; len(u.Fields) > 0 || len(u.Review) > 0 || u.feeGoods > 0 {
			updates = append(updates, *u)
		}
	}
	return updates, relatedG2B(append(append([]g2bRow{}, contracts...), dlvrs...), used, appNo, schools)
}

func findG2B(x g2bItem, byID map[string]g2bItem, no string, pool []g2bRow, shop bool, appNo map[string]bool) (g2bRow, string, bool) {
	if no != "" && (!shop || reShopNo.MatchString(no)) {
		m := reAppNo.FindStringSubmatch(no)
		if m == nil {
			return g2bRow{}, "", false
		}
		for _, r := range pool {
			if r.Base == m[1] {
				return r, "", true
			}
		}
		return g2bRow{}, "", false
	}
	if x.Phase == "총괄" {
		return g2bRow{}, "", false
	}
	who := x.Contractor
	if strings.TrimSpace(who) == "" && x.ParentID != nil { // 차수 항목은 계약자를 총괄에만 적기도 한다
		who = byID[*x.ParentID].Contractor
	}
	biz := map[string]bool{}
	for _, b := range reBizno.FindAllString(who, -1) {
		biz[strings.ReplaceAll(b, "-", "")] = true
	}
	var hit, named []g2bRow
	if shop { // 공동구매는 계약자(조합)와 대장의 업체가 달라 메모의 납품요구번호나 이름·금액으로 찾는다
		for _, r := range pool {
			if !appNo[r.Base] && strings.Contains(x.Note, r.Base) {
				return r, "메모의 납품요구번호", true
			}
		}
		for _, r := range pool {
			if !appNo[r.Base] && r.Amount > 0 && r.Amount == g2bInt(x.Amount)-feeOf(x.Note) && shopNorm(r.Name) == shopNorm(x.Name) {
				return r, "납품요구명·물품대금", true
			}
		}
	}
	for _, r := range pool {
		if appNo[r.Base] { // 이미 다른 항목의 번호
			continue
		}
		same := false
		for _, b := range r.Biznos {
			same = same || biz[b]
		}
		if !same {
			continue
		}
		if shop {
			if n := shopNorm(x.Name); n != "" && n == shopNorm(r.Name) {
				named = append(named, r)
			}
			same = r.Amount > 0 && r.Amount == g2bInt(x.Amount)-feeOf(x.Note)
		} else {
			same = g2bNorm(r.Name) == g2bNorm(x.Name) && g2bNth(r.Name) == itemNth(x)
		}
		if same {
			hit = append(hit, r)
		}
	}
	if shop && len(hit) == 0 && len(named) == 1 { // 변경으로 금액이 달라진 납품요구
		return named[0], "업체·납품요구명", true
	}
	if len(hit) != 1 { // 둘 이상이면 짐작하지 않는다
		return g2bRow{}, "", false
	}
	if shop {
		return hit[0], "업체·물품대금", true
	}
	return hit[0], "업체·계약명", true
}

// 대장에 없는 내 학교 계약
func relatedG2B(rows []g2bRow, used, appNo map[string]bool, schools []string) []g2bRelated {
	names := []string{}
	for _, s := range schools {
		if s = strings.TrimSpace(s); s != "" && !strings.HasPrefix(s, "*") {
			names = append(names, s)
		}
	}
	sort.SliceStable(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	out := []g2bRelated{}
	for _, r := range rows {
		if used[r.Base] || appNo[r.Base] {
			continue
		}
		flat := strings.NewReplacer("초등학교", "초", "중학교", "중", "고등학교", "고").Replace(r.Name)
		for _, s := range names {
			if strings.Contains(flat, s) {
				out = append(out, g2bRelated{Key: r.no(), Kind: r.Kind, School: s, Name: r.Name, No: r.no(), Contractor: r.Contractor, Amount: r.Amount, ContractDate: r.Date, StartDate: r.Start, EndDate: r.End, Method: r.Method, URL: r.URL})
				break
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ContractDate > out[j].ContractDate })
	return out
}

// ---------- 핸들러 ----------

func handleG2BCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", 405)
		return
	}
	var in struct {
		Bgn     string    `json:"bgn"`
		End     string    `json:"end"`
		Items   []g2bItem `json:"items"`
		Schools []string  `json:"schools"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<20)).Decode(&in); err != nil {
		http.Error(w, "잘못된 요청", 400)
		return
	}
	s := loadSettings()
	if s.G2BKey == "" {
		http.Error(w, "나라장터 인증키가 없습니다. 설정에서 넣어 주세요", 400)
		return
	}
	bgn, e1 := time.Parse("2006-01-02", in.Bgn)
	end, e2 := time.Parse("2006-01-02", in.End)
	if e1 != nil || e2 != nil || bgn.After(end) || end.Sub(bgn) > 370*24*time.Hour {
		http.Error(w, "조회 기간을 확인해 주세요(최대 370일)", 400)
		return
	}
	res, err := fetchG2B(r.Context(), httpClient(30*time.Second), s.G2BKey, s.G2BInst, bgn, end)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	var contracts, dlvrs []g2bRow
	for _, x := range res.rows {
		if x.Kind == "관급자재" {
			dlvrs = append(dlvrs, x)
		} else {
			contracts = append(contracts, x)
		}
	}
	ups, rel := matchG2B(in.Items, contracts, dlvrs, in.Schools)
	ups = reviewG2B(r.Context(), s.G2BKey, in.Items, ups, rel)
	if res.failed == nil {
		res.failed = []string{}
	}
	writeJSON(w, map[string]any{"updates": ups, "related": rel, "calls": res.calls, "contracts": len(res.rows), "failed": res.failed})
}

// 문서등록대장이 있으면 대금 차이의 이유와 새 계약의 담당자를 붙인다. 없으면 원래 결과 그대로
func reviewG2B(ctx context.Context, key string, items []g2bItem, ups []g2bUpdate, rel []g2bRelated) []g2bUpdate {
	var reg *register
	p, err := loadPeople()
	if err == nil {
		reg, _ = loadRegister(p.DocsRoot)
	}
	byID := map[string]g2bItem{}
	for _, x := range items {
		byID[x.ID] = x
	}
	for i := range ups {
		u := &ups[i]
		x := byID[u.ID]
		base, _, _ := strings.Cut(u.No, "-")
		if u.feeGoods > 0 {
			fillFee(u, x, findFee(reg, x.Name, x.School, base, u.feeGoods))
		}
		if u.Diff == nil || reg == nil {
			continue
		}
		v, total := explainDiff(reg, x, *u.Diff, func() dlvrItems {
			return fetchDlvrItems(ctx, httpClient(20*time.Second), key, u.Diff.no)
		})
		u.Verdict = &v
		if total > 0 {
			u.Fields["amount"] = total
			u.NoteAdd = fmt.Sprintf("[나라장터 %s] 금액 %s → %s · 품대 %s→%s / 수수료 %s→%s", time.Now().Format("2006.01.02"), won(g2bInt(x.Amount)), won(total), won(u.Diff.App), won(u.Diff.G2B), won(feeOf(x.Note)), won(total-u.Diff.G2B))
		}
		keep := []string{}
		for _, t := range u.Review { // 판정이 대신한다
			if !strings.HasPrefix(t, "물품대금이 다릅니다") {
				keep = append(keep, t)
			}
		}
		u.Review = keep
	}
	at := map[string]int{}
	for i, u := range ups {
		at[u.ID] = i
	}
	for _, x := range items { // 진행 중인데 준공·검수 공문이 있는 계약
		if x.Status != "진행" {
			continue
		}
		amt := g2bInt(x.Amount)
		d := findDone(reg, x.Name, x.Phase, x.School, amt, amt-feeOf(x.Note))
		if d == nil {
			continue
		}
		i, ok := at[x.ID]
		if !ok {
			i = len(ups)
			ups = append(ups, g2bUpdate{ID: x.ID, Name: x.Name, No: x.No, Fields: map[string]any{}, Review: []string{}})
		}
		ups[i].Fields["status"], ups[i].Done = "완료", d
		ups[i].Review = append(ups[i].Review, "준공·검수 공문이 있습니다: "+d.Doc+" "+d.Text)
	}
	for i := range rel {
		r := &rel[i]
		r.Done = findDone(reg, r.Name, g2bNth(r.Name), r.School, r.Amount)
		if r.Kind == "관급자재" && r.Amount > 0 {
			base, _, _ := strings.Cut(r.No, "-")
			f := findFee(reg, r.Name, r.School, base, r.Amount)
			r.Goods, r.Fee, r.FeeEst, r.FeeNote, r.Amount = f.Goods, f.Fee, f.Est, f.note(), f.Goods+f.Fee
		}
		if reg != nil {
			m := p.assign(reg, r.Name, r.School)
			r.Manager, r.Job, r.By, r.Why = m.Name, m.Job, m.By, m.Why
		}
	}
	out := []g2bUpdate{}
	for _, u := range ups {
		if len(u.Fields) > 0 || len(u.Review) > 0 || u.Verdict != nil {
			out = append(out, u)
		}
	}
	return out
}
