package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 문서등록대장(저장해 둔 공문 목록과 본문 텍스트)을 근거로
//  1) 계약마다 담당자를 정하고(발주·검수·변경계약 공문의 최근 기안자)
//  2) 나라장터와 대장의 관급 대금이 다를 때 어느 쪽이 맞는지 판정한다.
// 직원 이름·연락처와 공문 폴더 위치는 데이터 폴더의 담당자목록.json에만 둔다(저장소에 올리지 않음).

const peopleName = "담당자목록.json"

type person struct {
	Name    string   `json:"name"`
	Job     string   `json:"job"`     // 직렬: 건축·토목·전기·기계 …
	IDs     []string `json:"ids"`     // 공문 끝 서명의 메일 아이디, 내선번호
	Schools []string `json:"schools"` // 업무분장의 담당 학교
}

type peopleFile struct {
	Me       string   `json:"me"`
	DocsRoot string   `json:"docsRoot"` // 파일목록.csv와 _본문텍스트가 있는 폴더
	People   []person `json:"people"`
}

func loadPeople() (*peopleFile, error) {
	b, err := os.ReadFile(filepath.Join(dataDir, peopleName))
	if err != nil {
		return nil, errors.New(peopleName + "이 없습니다")
	}
	var p peopleFile
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(b), "\ufeff")), &p); err != nil {
		return nil, errors.New(peopleName + " 형식이 잘못됐습니다: " + err.Error())
	}
	return &p, nil
}

func (p *peopleFile) job(name string) string {
	for _, x := range p.People {
		if x.Name == name {
			return x.Job
		}
	}
	return ""
}

// ---------- 문서등록대장 ----------

type regDoc struct {
	Year, No int
	Path     string // 본문 텍스트
	Title    string
	From     string // 접수 공문의 발신기관(생산 공문은 빈 값)
	flat     string
	keys     map[string]bool
	grams    map[string]bool
}

func (d *regDoc) label() string { return fmt.Sprintf("%d-%d", d.Year, d.No) }

type register struct {
	docs []*regDoc // 최근 것부터
	mu   sync.Mutex
	text map[string]string
	done *register // 준공·검수 공문만(done.go)
}

var (
	regMu     sync.Mutex
	regCache  *register
	regStamp  string
	reRegFile = regexp.MustCompile(`^\([^()]*-(\d+) \(본문\)([^)]*)\)\s*(.*?)(?:\.odt|\.)?$`)
)

func loadRegister(root string) (*register, error) {
	path := filepath.Join(root, "파일목록.csv")
	st, err := os.Stat(path)
	if err != nil {
		return nil, errors.New("문서등록대장 목록(파일목록.csv)을 찾지 못했습니다")
	}
	regMu.Lock()
	defer regMu.Unlock()
	stamp := path + st.ModTime().String()
	if regCache != nil && regStamp == stamp {
		return regCache, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	reg := &register{text: map[string]string{}}
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(row) < 4 {
			continue
		}
		m := reRegFile.FindStringSubmatch(row[3])
		year, _ := strconv.Atoi(strings.TrimPrefix(row[0], "\ufeff"))
		if m == nil || year == 0 {
			continue
		}
		no, _ := strconv.Atoi(m[1])
		sub := filepath.Join(root, "_본문텍스트")
		if year < time.Now().Year() {
			if _, err := os.Stat(filepath.Join(sub, row[0])); err == nil {
				sub = filepath.Join(sub, row[0])
			}
		}
		d := &regDoc{Year: year, No: no, Path: filepath.Join(sub, row[2], m[1]+".txt"), From: strings.TrimSpace(m[2]), Title: m[3]}
		d.flat = flatName(d.Title)
		d.keys, d.grams = nameKeys(d.flat), grams(d.flat)
		if strings.Contains(d.Title, "결재취소") {
			continue
		}
		reg.docs = append(reg.docs, d)
	}
	sort.SliceStable(reg.docs, func(i, j int) bool {
		a, b := reg.docs[i], reg.docs[j]
		return a.Year > b.Year || a.Year == b.Year && a.No > b.No
	})
	regCache, regStamp = reg, stamp
	return reg, nil
}

func (r *register) body(d *regDoc) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.text[d.Path]
	if !ok {
		b, _ := os.ReadFile(d.Path)
		t = string(b)
		r.text[d.Path] = t
	}
	return t
}

// ---------- 계약명 ↔ 공문 제목 ----------

var reNth = regexp.MustCompile(`\d+(?:차|회|순위)`)

func flatName(s string) string {
	s = strings.NewReplacer("서울특별시", "", "서울여", "서울여", "서울", "", "초등학교", "초", "중학교", "중", "고등학교", "고", "장기계속", "", "장기", "", "총차", "", "구매", "").Replace(s)
	return reG2BMark.ReplaceAllString(s, "")
}

// 같은 학교·같은 사업이라도 서로 다른 계약임을 가르는 낱말. 이름과 제목에서 똑같이 나와야 같은 계약으로 본다
var nameWords = []string{"전기", "통신", "소방", "기계", "감리", "설계의도", "기술지도", "안전점검", "안전보건대장", "임목", "가연성", "불연성", "건설폐기물", "지정폐기물", "석면",
	"관급자재", "철근", "레미콘", "시멘트", "승강기", "분전반", "공기순환기", "공기순환용", "후드", "복사난방기", "자동제어", "골재", "콘크리트관", "이중벽관", "타일", "벽돌", "덱플레이트", "창", "문세트", "차양", "울타리", "그레이팅", "벤치", "석제", "블럭",
	"모듈러", "부대공사", "건설사업관리", "경제성", "매장", "내진", "구조", "해체", "방수", "도장", "환기", "냉난방", "화장실", "외벽", "바닥", "석축", "공기질", "위험도", "꿈담", "수배전"}

func nameKeys(flat string) map[string]bool {
	out := map[string]bool{}
	s := strings.NewReplacer("감독권한대행등", "", "건설재해", "재해", "설계변경", "", "구조물", "").Replace(flat)
	for _, w := range nameWords {
		if strings.Contains(s, w) {
			out[w] = true
		}
	}
	if strings.Contains(s, "설계용역") {
		out["설계용역"] = true
	}
	return out
}

func grams(s string) map[string]bool {
	r := []rune(reNth.ReplaceAllString(s, ""))
	out := map[string]bool{}
	for i := 0; i+1 < len(r); i++ {
		out[string(r[i:i+2])] = true
	}
	return out
}

// 계약명이 공문 제목에 얼마나 들어 있는지(0~1). 가르는 낱말이 다르면 0
func nameScore(keys, g map[string]bool, d *regDoc) float64 {
	if len(g) == 0 {
		return 0
	}
	for k := range keys {
		if !d.keys[k] && k != "관급자재" { // "관급자재"는 제목에서 자주 빠진다
			return 0
		}
	}
	for k := range d.keys {
		if !keys[k] && k != "관급자재" {
			return 0
		}
	}
	hit := 0
	for k := range g {
		if d.grams[k] {
			hit++
		}
	}
	return float64(hit) / float64(len(g))
}

func inName(flat, school string) bool {
	return school != "" && !strings.HasPrefix(school, "*") && strings.Contains(flat, flatName(school))
}

var reLead = regexp.MustCompile(`^(.{2,8}?)외\d+교`)

func (r *register) find(name, school string, min float64, ok func(*regDoc) bool, max int) []*regDoc {
	flat := flatName(strings.SplitN(name, " - ", 2)[0])
	keys, g := nameKeys(flat), grams(flat)
	lead := "" // "가초 외 3교"는 앞 학교가 같아야 같은 계약
	if m := reLead.FindStringSubmatch(flat); m != nil {
		lead = m[0]
	}
	var out []*regDoc
	for _, d := range r.docs {
		if !ok(d) || (inName(flat, school) && !inName(d.flat, school)) || !strings.Contains(d.flat, lead) {
			continue
		}
		if nameScore(keys, g, d) >= min {
			if out = append(out, d); len(out) == max {
				break
			}
		}
	}
	return out
}

// ---------- 담당자 ----------

var (
	reWorkDoc = regexp.MustCompile(`계약 ?요청|집행|발주|구매|검수|검사|기성|준공|완수|정산|종결|변경|연장|중지|해제|착공|착수|납품|단가|설계 ?검토|감독`)
	reMailID  = regexp.MustCompile(`([A-Za-z0-9._]+)@[a-z.]+`)
	rePhone   = regexp.MustCompile(`전화\s*[\d-]*-(\d{4})`)
)

// 생산 공문 끝 서명에서 기안자. 내부 보고서처럼 서명이 없으면 빈 값
func (p *peopleFile) drafter(text string) string {
	r := []rune(text)
	if len(r) > 700 {
		r = r[len(r)-700:]
	}
	tail := string(r)
	look := func(id string) string {
		for _, x := range p.People {
			for _, v := range x.IDs {
				if strings.EqualFold(v, id) {
					return x.Name
				}
			}
		}
		return ""
	}
	if m := reMailID.FindAllStringSubmatch(tail, -1); m != nil {
		if n := look(m[len(m)-1][1]); n != "" {
			return n
		}
	}
	if m := rePhone.FindStringSubmatch(tail); m != nil {
		return look(m[1])
	}
	return ""
}

// 계약명으로 직렬을 짐작한다
func tradeOf(name string) string {
	f := flatName(name)
	for _, t := range []struct {
		job   string
		words []string
	}{
		{"전기", []string{"전기", "통신", "분전반", "수배전", "태양광", "조명"}},
		{"기계", []string{"소방", "기계", "환기", "공기순환", "후드", "냉난방", "복사난방", "승강기", "자동제어", "급식기구"}},
		{"토목", []string{"토목", "비탈면", "석축", "안전점검", "매장"}},
	} {
		for _, w := range t.words {
			if strings.Contains(f, w) {
				return t.job
			}
		}
	}
	return "건축"
}

type mgrResult struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Job  string `json:"job"`
	By   string `json:"by"` // doc: 그 계약의 공문, guess: 같은 학교·직렬 공문이나 업무분장
	Why  string `json:"why"`
}

func (p *peopleFile) assign(reg *register, name, school string) mgrResult {
	work := func(d *regDoc) bool { return d.From == "" && reWorkDoc.MatchString(d.Title) }
	for _, d := range reg.find(name, school, 0.72, work, 12) {
		if n := p.drafter(reg.body(d)); n != "" {
			return mgrResult{Name: n, Job: p.job(n), By: "doc", Why: "공문 " + d.label() + " " + d.Title}
		}
	}
	trade := tradeOf(name)
	for _, x := range p.People { // 업무분장에 그 학교 담당으로 적힌 사람
		if x.Job != trade {
			continue
		}
		for _, s := range x.Schools {
			if inName(flatName(name), s) || s == school {
				return mgrResult{Name: x.Name, Job: x.Job, By: "guess", Why: "업무분장: " + s + " " + trade}
			}
		}
	}
	if school == "" || strings.HasPrefix(school, "*") {
		return mgrResult{}
	}
	n := 0
	for _, d := range reg.docs { // 같은 학교에서 같은 직렬 일을 최근에 한 사람
		if !work(d) || !inName(d.flat, school) || tradeOf(d.Title) != trade {
			continue
		}
		if who := p.drafter(reg.body(d)); who != "" && p.job(who) == trade {
			return mgrResult{Name: who, Job: trade, By: "guess", Why: "같은 학교 " + trade + " 공문 " + d.label() + " " + d.Title}
		}
		if n++; n > 40 {
			break
		}
	}
	return mgrResult{}
}

func (p *peopleFile) assignAll(reg *register, items []g2bItem) []mgrResult {
	out := make([]mgrResult, len(items))
	at := map[string]int{}
	for i, x := range items {
		out[i] = p.assign(reg, x.Name, x.School)
		out[i].ID = x.ID
		at[x.ID] = i
	}
	for i, x := range items { // 차수와 총괄은 공문으로 확인된 쪽을 따른다
		if x.ParentID == nil {
			continue
		}
		j, ok := at[*x.ParentID]
		if !ok {
			continue
		}
		if out[i].By != "doc" && out[j].By == "doc" {
			out[i] = mgrResult{x.ID, out[j].Name, out[j].Job, "doc", out[j].Why}
		} else if out[j].By != "doc" && out[i].By == "doc" {
			out[j] = mgrResult{items[j].ID, out[i].Name, out[i].Job, "doc", out[i].Why}
		}
	}
	return out
}

func handleManagers(w http.ResponseWriter, r *http.Request) {
	p, err := loadPeople()
	if err != nil {
		writeJSON(w, map[string]any{"ready": false, "error": err.Error()})
		return
	}
	people := []map[string]string{}
	for _, x := range p.People {
		people = append(people, map[string]string{"name": x.Name, "job": x.Job})
	}
	out := map[string]any{"ready": true, "me": p.Me, "people": people}
	if r.Method == http.MethodPost {
		var in struct {
			Items []g2bItem `json:"items"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<20)).Decode(&in); err != nil {
			http.Error(w, "잘못된 요청", 400)
			return
		}
		reg, err := loadRegister(p.DocsRoot)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		out["results"] = p.assignAll(reg, in.Items)
	}
	writeJSON(w, out)
}

// ---------- 관급 대금이 다른 이유 ----------

type g2bDiff struct {
	App int64 `json:"app"` // 대장 물품대금(수수료 제외)
	G2B int64 `json:"g2b"` // 나라장터 물품대금
	no  string
	ord string
}

type g2bVerdict struct {
	State string   `json:"state"` // app: 대장이 맞음, g2b: 나라장터가 맞음, check: 확인 필요
	Text  string   `json:"text"`
	Why   []string `json:"why"`
}

var (
	reMoney   = regexp.MustCompile(`\d{1,3}(?:,\d{3})+`)
	reReason  = regexp.MustCompile(`변경 ?사유\s*[:：]?\s*([^\r\n]+)`)
	reRecvDay = regexp.MustCompile(`접수[^()]*\(\s*(\d{4})\. ?(\d{1,2})\. ?(\d{1,2})`)
)

func moneys(text string) []int64 {
	var out []int64
	for _, s := range reMoney.FindAllString(text, -1) {
		out = append(out, g2bInt(s))
	}
	return out
}

// 공문 표에서 b 바로 앞에 적힌 금액(변경 전)과 a 바로 뒤에 적힌 금액(변경 후)
func moneyBefore(list []int64, b int64) (int64, bool) {
	for i, v := range list {
		if v == b && i > 0 {
			return list[i-1], true
		}
	}
	return 0, false
}

func moneyPair(list []int64, a, b int64) bool {
	for i := 0; i+1 < len(list); i++ {
		if list[i] == a && list[i+1] == b {
			return true
		}
	}
	return false
}

func moneyAfter(list []int64, a int64) (int64, bool) {
	for i := 0; i+1 < len(list); i++ {
		if list[i] == a {
			return list[i+1], true
		}
	}
	return 0, false
}

// 납품요구 품목이 수량만 바뀌고 단가는 처음 그대로인지
type dlvrItems struct {
	ok, qtyChanged, priceChanged bool
}

func fetchDlvrItems(ctx context.Context, c *http.Client, key, no string) dlvrItems {
	q := url.Values{"inqryDiv": {"2"}, "dlvrReqNo": {no}}
	rows, _, err := g2bPage(ctx, c, key, "at/ShoppingMallPrdctInfoService/getDlvrReqDtlInfoList", q, 1)
	if err != nil || len(rows) == 0 {
		return dlvrItems{}
	}
	return compareDlvr(rows)
}

func compareDlvr(rows []map[string]any) dlvrItems {
	first, last := "", ""
	for _, m := range rows {
		o := g2bStr(m, "dlvrReqChgOrd")
		if first == "" || o < first {
			first = o
		}
		if o > last {
			last = o
		}
	}
	type line struct{ price, qty string }
	at := func(ord string) map[string]line {
		out := map[string]line{}
		for _, m := range rows {
			if g2bStr(m, "dlvrReqChgOrd") == ord {
				out[g2bStr(m, "prdctIdntNo")] = line{g2bStr(m, "prdctUprc"), g2bStr(m, "dlvrReqQty")}
			}
		}
		return out
	}
	a, b := at(first), at(last)
	r := dlvrItems{ok: true}
	for k, y := range b {
		x, ok := a[k]
		if !ok || x.price != y.price {
			r.priceChanged = r.priceChanged || ok
			r.qtyChanged = r.qtyChanged || !ok
		}
		if ok && x.qty != y.qty {
			r.qtyChanged = true
		}
	}
	return r
}

func ordText(ord string) string {
	if ord == "00" {
		return "최초 납품요구"
	}
	return "변경 " + ord + "차"
}

// explainDiff는 변경계약서를 찾아 어느 금액이 맞는지 정한다. total은 나라장터가 맞을 때 넣을 계약금액(수수료 포함)
func explainDiff(reg *register, x g2bItem, d g2bDiff, items func() dlvrItems) (v g2bVerdict, total int64) {
	amount := g2bInt(x.Amount)
	// 금액으로 다시 확인하므로 이름은 느슨하게 찾는다
	docs := reg.find(x.Name, x.School, 0.5, func(r *regDoc) bool { return r.From != "" && strings.Contains(r.Title, "변경계약서") }, 40)
	say := func(r *regDoc, t string) []string {
		day := ""
		if m := reRecvDay.FindStringSubmatch(t); m != nil {
			day = fmt.Sprintf(" (%s.%s.%s. 접수)", m[1], m[2], m[3])
		}
		out := []string{"근거: 변경계약서 " + r.label() + day + " " + r.Title}
		if m := reReason.FindStringSubmatch(t); m != nil {
			out = append(out, "변경사유: "+strings.TrimSpace(m[1]))
		}
		return out
	}
	gap := d.App - d.G2B
	for _, r := range docs { // 최근 변경계약서부터
		t := reg.body(r)
		list := moneys(t)
		if moneyPair(list, d.App, d.G2B) { // 대장이 변경 전, 나라장터가 변경 후
			if to, ok := moneyAfter(list, amount); ok && amount > 0 && to >= d.G2B && to-d.G2B < d.G2B/50+1 {
				total = to
			}
			return g2bVerdict{"g2b", fmt.Sprintf("나라장터 금액이 맞습니다. 변경계약서로 품대가 %s → %s원이 됐는데 대장에 아직 안 들어갔습니다.", won(d.App), won(d.G2B)), say(r, t)}, total
		}
		before, ok := moneyBefore(list, d.App)
		if !ok {
			continue
		}
		why := say(r, t)
		if before == d.G2B {
			return g2bVerdict{"app", fmt.Sprintf("대장 금액이 맞습니다. 변경계약서로 품대가 %s → %s원이 됐고, 나라장터(%s)에는 이 변경이 아직 안 올라가 변경 전 금액으로 남아 있습니다.", won(before), won(d.App), ordText(d.ord)), why}, 0
		}
		it := items()
		if gap > 0 && strings.Contains(t, "단가") && it.ok && !it.priceChanged {
			return g2bVerdict{"app", fmt.Sprintf("대장 금액이 맞습니다. 변경계약서의 변경 후 품대가 %s원입니다. 나라장터(%s)는 수량만 고치고 단가는 처음 그대로라, 단가 인상분 %s원만큼 적게 나옵니다.", won(d.App), ordText(d.ord), won(gap)), why}, 0
		}
		return g2bVerdict{"app", fmt.Sprintf("대장 금액이 변경계약서의 변경 후 품대(%s원)와 같습니다. 나라장터와 %s원 차이 나는 이유는 공문에서 확인되지 않았습니다.", won(d.App), won(gap)), why}, 0
	}
	for _, r := range docs {
		if t := reg.body(r); strings.Contains(t, won(d.G2B)) {
			return g2bVerdict{"check", "나라장터 금액이 적힌 변경계약서가 있습니다. 대장 금액의 근거는 찾지 못했으니 공문을 열어 확인하세요.", say(r, t)}, 0
		}
	}
	text := "변경계약서에서 대장 금액의 근거를 찾지 못했습니다."
	if d.ord > "00" {
		text = "나라장터는 " + ordText(d.ord) + "까지 반영됐는데 해당 변경계약서를 문서등록대장에서 찾지 못했습니다. 변경계약서가 접수되면 확인하세요."
	}
	return g2bVerdict{"check", text, []string{}}, 0
}
