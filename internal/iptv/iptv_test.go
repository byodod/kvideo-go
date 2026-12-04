package iptv

import "testing"

const m3uSample = `#EXTM3U x-tvg-url="http://example.com/epg.xml"
#EXTINF:-1 tvg-id="cctv1" tvg-name="CCTV-1 综合" tvg-logo="http://logo/1.png" group-title="央视",CCTV-1 综合
http://example.com/cctv1.m3u8
#EXTINF:-1 tvg-name="CCTV-2" group-title="央视",CCTV-2 财经
http://example.com/cctv2.m3u8
#EXTINF:-1 group-title="卫视",湖南卫视
http://example.com/hunan.m3u8
`

func TestParseM3U(t *testing.T) {
	ch := ParseM3U(m3uSample)
	if len(ch) != 3 {
		t.Fatalf("channels=%d want 3", len(ch))
	}
	if ch[0].Name != "CCTV-1 综合" || ch[0].Group != "央视" || ch[0].Logo == "" {
		t.Fatalf("first channel wrong: %+v", ch[0])
	}
	if ch[2].Group != "卫视" {
		t.Fatalf("group lost: %+v", ch[2])
	}
}

const txtSample = `央视,#genre#
CCTV-1,http://example.com/1.m3u8
CCTV-2 财经,http://example.com/2.m3u8
卫视,#genre#
湖南卫视,http://example.com/hunan.m3u8
# a comment line
坏行没有地址
`

func TestParseTXT(t *testing.T) {
	ch := ParseTXT(txtSample)
	if len(ch) != 3 {
		t.Fatalf("channels=%d want 3 (%+v)", len(ch), ch)
	}
	if ch[0].Name != "CCTV-1" || ch[0].Group != "央视" || ch[0].URL != "http://example.com/1.m3u8" {
		t.Fatalf("channel 0 wrong: %+v", ch[0])
	}
	if ch[2].Group != "卫视" {
		t.Fatalf("group not applied: %+v", ch[2])
	}
}

func TestParseTXTStripsHeaderSuffix(t *testing.T) {
	ch := ParseTXT("测试台,http://example.com/x.m3u8$UA=foo")
	if len(ch) != 1 || ch[0].URL != "http://example.com/x.m3u8" {
		t.Fatalf("suffix not stripped: %+v", ch)
	}
}

const jsonSample = `{
  "lives": [
    {"name": "央视", "channels": [
      {"name": "CCTV-1", "urls": ["http://example.com/1.m3u8", "http://backup/1.m3u8"]},
      {"name": "CCTV-2", "url": "http://example.com/2.m3u8"}
    ]},
    {"name": "卫视", "channels": [{"name": "湖南卫视", "urls": ["http://example.com/hunan.m3u8"]}]}
  ]
}`

func TestParseJSONTVBox(t *testing.T) {
	ch := ParseJSON(jsonSample)
	if len(ch) != 3 {
		t.Fatalf("channels=%d want 3", len(ch))
	}
	if ch[0].Group != "央视" || ch[0].URL != "http://example.com/1.m3u8" {
		t.Fatalf("tvbox shape wrong: %+v", ch[0])
	}
	if ch[2].Group != "卫视" {
		t.Fatalf("group lost: %+v", ch[2])
	}
}

func TestParseJSONList(t *testing.T) {
	ch := ParseJSON(`[{"name":"A台","url":"http://a/1.m3u8","group":"测试"},{"name":"坏","url":"ftp://x"}]`)
	if len(ch) != 1 || ch[0].Name != "A台" {
		t.Fatalf("list shape wrong: %+v", ch)
	}
}

func TestDetectAndParse(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		format string
		count  int
	}{
		{"m3u", m3uSample, FormatM3U, 3},
		{"txt", txtSample, FormatTXT, 3},
		{"json", jsonSample, FormatJSON, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ch, format := Parse(tc.input)
			if format != tc.format {
				t.Fatalf("format=%s want %s", format, tc.format)
			}
			if len(ch) != tc.count {
				t.Fatalf("channels=%d want %d", len(ch), tc.count)
			}
		})
	}
}

func TestParseContinuesAfterUnknownLines(t *testing.T) {
	ch, _ := Parse("#EXTINF:-1,台\nnot-a-url\n#EXTINF:-1,台2\nhttp://ok/2.m3u8\n")
	if len(ch) != 1 || ch[0].URL != "http://ok/2.m3u8" {
		t.Fatalf("unexpected: %+v", ch)
	}
}

