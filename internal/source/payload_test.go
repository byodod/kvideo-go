package source

import (
	"encoding/json"
	"testing"

	"kvideo/internal/model"
)

// Real MacCMS deployments are inconsistent: page/limit are often strings while
// pagecount/total are numbers, and display fields switch between string/number.
const realSearchPayload = `{
  "code": 1,
  "msg": "数据列表",
  "page": "1",
  "pagecount": 1,
  "limit": "20",
  "total": 2,
  "list": [
    {
      "vod_id": 55212,
      "type_id": 26,
      "vod_name": "庆余年第二季",
      "vod_remarks": "全36集",
      "vod_year": 2024,
      "vod_area": "中国大陆",
      "vod_lang": "国语",
      "vod_pic": null,
      "vod_content": 12345
    },
    {
      "vod_id": "abc",
      "vod_name": "测试",
      "vod_year": "2023",
      "vod_remarks": 36
    }
  ]
}`

func TestTolerantSearchPayload(t *testing.T) {
	var resp model.SearchResponse
	if err := json.Unmarshal([]byte(realSearchPayload), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if int(resp.Code) != 1 || int(resp.Page) != 1 || int(resp.PageCount) != 1 || int(resp.Total) != 2 {
		t.Fatalf("envelope wrong: code=%d page=%d pagecount=%d total=%d", resp.Code, resp.Page, resp.PageCount, resp.Total)
	}
	if len(resp.List) != 2 {
		t.Fatalf("items=%d", len(resp.List))
	}
	first := resp.List[0]
	if first.ID.String() != "55212" || first.Name != "庆余年第二季" {
		t.Fatalf("first item wrong: %+v", first)
	}
	if first.Year != "2024" || first.Remarks != "全36集" || first.Content != "12345" {
		t.Fatalf("scalar conversion wrong: year=%q remarks=%q content=%q", first.Year, first.Remarks, first.Content)
	}
	if resp.List[1].ID.String() != "abc" {
		t.Fatalf("string id lost: %+v", resp.List[1])
	}
}

func TestTolerantDetailPayload(t *testing.T) {
	body := `{
      "code": 1,
      "list": [{
        "vod_id": 7,
        "vod_name": "测试片",
        "vod_year": 2024,
        "vod_remarks": 1080,
        "vod_play_from": "m3u8",
        "vod_play_url": "第1集$http://cdn/1.m3u8#第2集$http://cdn/2.m3u8"
      }]
    }`
	var resp model.DetailResponse
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	row := resp.List[0]
	if row.ID.String() != "7" || row.Year != "2024" || row.Remarks != "1080" {
		t.Fatalf("detail row wrong: %+v", row)
	}
	eps := ParseEpisodes(row.PlayURL)
	if len(eps) != 2 {
		t.Fatalf("episodes=%d", len(eps))
	}
}
