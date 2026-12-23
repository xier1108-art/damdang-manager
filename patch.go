package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// 예약작업 등 앱 밖에서 대장의 몇 칸만 고칠 때 쓴다(담당사업관리.exe --patch 입력.json 결과.json, POST /api/patch).
// 지금 값이 expect와 다르면 그 항목은 고치지 않는다.

type extChange struct {
	ID     string         `json:"id"`
	Source string         `json:"source"`
	Expect map[string]any `json:"expect"`
	Set    map[string]any `json:"set"`
	Note   string         `json:"note"` // 메모 끝에 붙일 줄
}

type extResult struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"` // 반영 | 이미 반영 | 건너뜀
	Reason string `json:"reason"`
}

// 화면이 아직 모르는 외부 반영. 화면이 옛 데이터를 저장해도 되돌아가지 않게 다시 입힌다(mu로 보호)
type extPending struct {
	extChange
	entry map[string]any
}

var extWaiting []extPending

var extFields = map[string]bool{"no": true, "amount": true, "status": true, "contractDate": true, "startDate": true, "endDate": true}

func sameVal(a, b any) bool {
	if isNum(a) || isNum(b) { // 금액은 숫자나 숫자 문자열
		return g2bInt(a) == g2bInt(b)
	}
	return strings.TrimSpace(anyStr(a)) == strings.TrimSpace(anyStr(b))
}

func isNum(v any) bool { _, ok := v.(float64); return ok }

func anyStr(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case float64:
		if x == 0 {
			return ""
		}
		return won(int64(x))
	}
	return fmt.Sprint(v)
}

func docItems(doc map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	list, _ := doc["items"].([]any)
	for _, x := range list {
		if m, ok := x.(map[string]any); ok {
			id, _ := m["id"].(string)
			out[id] = m
		}
	}
	return out
}

func hasHistory(it map[string]any, match func(map[string]any) bool) bool {
	list, _ := it["history"].([]any)
	for _, h := range list {
		if m, ok := h.(map[string]any); ok && match(m) {
			return true
		}
	}
	return false
}

func addNote(it map[string]any, line string) {
	note := strings.TrimRight(anyStr(it["note"]), " \r\n")
	if line == "" || strings.Contains(note, line) {
		return
	}
	it["note"] = strings.TrimLeft(note+"\n"+line, "\n")
}

// patchDoc은 doc을 직접 고치고, 고친 것만 pending으로 돌려준다
func patchDoc(doc map[string]any, changes []extChange, now string) ([]extResult, []extPending) {
	items := docItems(doc)
	res := []extResult{}
	var done []extPending
next:
	for _, c := range changes {
		it := items[c.ID]
		if it == nil {
			res = append(res, extResult{c.ID, "", "건너뜀", "대장에 없는 항목"})
			continue
		}
		title := anyStr(it["title"])
		if c.Source == "" || len(c.Set) == 0 {
			res = append(res, extResult{c.ID, title, "건너뜀", "source나 set이 비었음"})
			continue
		}
		if hasHistory(it, func(h map[string]any) bool { return h["source"] == c.Source }) {
			res = append(res, extResult{c.ID, title, "이미 반영", c.Source})
			continue
		}
		var log []any
		for k, v := range c.Set {
			if !extFields[k] {
				res = append(res, extResult{c.ID, title, "건너뜀", "고칠 수 없는 칸: " + k})
				continue next
			}
			if sameVal(it[k], v) {
				continue
			}
			want, ok := c.Expect[k]
			if !ok || !sameVal(it[k], want) {
				res = append(res, extResult{c.ID, title, "건너뜀", fmt.Sprintf("%s: 대장 값(%s)이 변경 전 값(%s)과 다름", k, anyStr(it[k]), anyStr(want))})
				continue next
			}
			log = append(log, map[string]any{"k": k, "from": it[k], "to": v})
		}
		if len(log) == 0 {
			res = append(res, extResult{c.ID, title, "이미 반영", "대장 값이 이미 같음"})
			continue
		}
		before := it["note"]
		for _, l := range log {
			m := l.(map[string]any)
			it[m["k"].(string)] = m["to"]
		}
		if addNote(it, c.Note); anyStr(it["note"]) != anyStr(before) {
			log = append(log, map[string]any{"k": "note", "from": before, "to": it["note"]})
		}
		entry := map[string]any{"at": now, "source": c.Source, "changes": log, "files": []any{}}
		hist, _ := it["history"].([]any)
		it["history"] = append(hist, entry)
		it["updatedAt"] = now
		done = append(done, extPending{c, entry})
		res = append(res, extResult{c.ID, title, "반영", ""})
	}
	return res, done
}

// mergeExt은 화면이 저장하려는 데이터에 아직 안 들어간 외부 반영을 입힌다. 화면이 받아 간 것은 목록에서 뺀다
func mergeExt(body []byte) []byte {
	if len(extWaiting) == 0 {
		return body
	}
	var doc map[string]any
	if json.Unmarshal(body, &doc) != nil {
		return body
	}
	items := docItems(doc)
	var left []extPending
	for _, p := range extWaiting {
		it := items[p.ID]
		if it == nil { // 화면에서 지운 항목
			continue
		}
		if hasHistory(it, func(h map[string]any) bool { return h["source"] == p.Source && h["at"] == p.entry["at"] }) {
			continue
		}
		left = append(left, p)
		for _, l := range p.entry["changes"].([]any) {
			m := l.(map[string]any)
			if k := m["k"].(string); k != "note" && sameVal(it[k], m["from"]) { // 그 사이 사용자가 고친 칸은 그대로 둔다
				it[k] = m["to"]
			}
		}
		addNote(it, p.Note)
		hist, _ := it["history"].([]any)
		it["history"] = append(hist, p.entry)
		if at, _ := p.entry["at"].(string); anyStr(it["updatedAt"]) < at {
			it["updatedAt"] = at
		}
	}
	extWaiting = left
	if len(left) == 0 {
		return body
	}
	out, err := marshalPlain(doc)
	if err != nil {
		return body
	}
	return out
}

func marshalPlain(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", " ")
	err := e.Encode(v)
	return bytes.TrimRight(b.Bytes(), "\n"), err
}

func applyExt(changes []extChange) ([]extResult, error) {
	mu.Lock()
	defer mu.Unlock()
	raw, err := os.ReadFile(dataPath())
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	res, done := patchDoc(doc, changes, time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	if len(done) == 0 {
		return res, nil
	}
	b, err := marshalPlain(doc)
	if err != nil {
		return nil, err
	}
	makeBackup("외부반영전")
	tmp := dataPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, dataPath()); err != nil {
		return nil, err
	}
	extWaiting = append(extWaiting, done...)
	return res, nil
}

func handlePatch(w http.ResponseWriter, r *http.Request) {
	// 브라우저의 다른 사이트가 부르지 못하게 JSON 요청만 받는다
	if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "method", 405)
		return
	}
	var in struct {
		Changes []extChange `json:"changes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&in); err != nil {
		http.Error(w, "잘못된 요청", 400)
		return
	}
	res, err := applyExt(in.Changes)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, map[string]any{"results": res})
}

// runPatch: 앱이 켜져 있으면 그 앱에 맡기고, 꺼져 있으면 파일을 직접 고친다. 창은 띄우지 않는다
func runPatch(in, out string) {
	save := func(v any) {
		b, _ := marshalPlain(v)
		os.WriteFile(out, b, 0o644)
	}
	b, err := os.ReadFile(in)
	if err != nil {
		save(map[string]any{"error": err.Error()})
		return
	}
	if u := checkRunning(); u != "" {
		c := http.Client{Timeout: 60 * time.Second}
		resp, err := c.Post(u+"api/patch", "application/json", bytes.NewReader(b))
		if err != nil {
			save(map[string]any{"error": err.Error()})
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		var v map[string]any
		if resp.StatusCode != 200 || json.Unmarshal(body, &v) != nil {
			save(map[string]any{"error": fmt.Sprintf("HTTP %d %s", resp.StatusCode, body)})
			return
		}
		v["mode"] = "앱 켜짐"
		save(v)
		return
	}
	var req struct {
		Changes []extChange `json:"changes"`
	}
	if err := json.Unmarshal(b, &req); err != nil {
		save(map[string]any{"error": err.Error()})
		return
	}
	res, err := applyExt(req.Changes)
	if err != nil {
		save(map[string]any{"error": err.Error()})
		return
	}
	save(map[string]any{"results": res, "mode": "앱 꺼짐"})
}
