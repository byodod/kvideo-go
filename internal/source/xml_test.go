package source

import "testing"

const xmlSearchBody = `<?xml version="1.0" encoding="utf-8"?>
<rss version="5.1">
  <list page="1" pagecount="2" pagesize="20" recordcount="30">
    <video>
      <id>101</id><name>测试影片</name><pic>http://img/1.jpg</pic>
      <type>动作</type><year>2025</year><area>大陆</area><lang>国语</lang>
      <remarks>HD 1080P</remarks><des>一段简介 &amp; 说明</des>
    </video>
    <video>
      <id>102</id><name>测试剧集</name><pic>http://img/2.jpg</pic>
      <type>剧情</type><remarks>更新至 6 集</remarks>
    </video>
  </list>
</rss>`

const xmlDetailBody = `<?xml version="1.0" encoding="utf-8"?>
<rss version="5.1">
  <list page="1" pagecount="1">
    <video>
      <id>101</id><name>测试影片</name><pic>http://img/1.jpg</pic>
      <type>动作</type><year>2025</year><remarks>HD</remarks><des>简介</des>
      <dl>
        <dd flag="m3u8">第1集$http://cdn/1.m3u8#第2集$http://cdn/2.m3u8</dd>
        <dd flag="mp4">正片$http://cdn/full.mp4</dd>
      </dl>
    </video>
  </list>
</rss>`

func TestLooksLikeXML(t *testing.T) {
	cases := map[string]bool{
		xmlSearchBody:            true,
		"  \n <rss></rss>":       true,
		`{"code":1,"list":[]}`:   false,
		`text/plain`:             false,
	}
	for body, want := range cases {
		if got := looksLikeXML([]byte(body)); got != want {
			t.Errorf("looksLikeXML(%q)=%v want %v", body, got, want)
		}
	}
	// UTF-8 BOM must not confuse detection.
	if !looksLikeXML(append([]byte{0xEF, 0xBB, 0xBF}, []byte(xmlSearchBody)...)) {
		t.Error("BOM-prefixed XML not detected")
	}
}

func TestParseSearchXML(t *testing.T) {
	res, err := parseSearchXML([]byte(xmlSearchBody))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(res.List) != 2 || res.PageCount != 2 {
		t.Fatalf("items=%d pagecount=%d", len(res.List), res.PageCount)
	}
	first := res.List[0]
	if first.ID.String() != "101" || first.Name != "测试影片" || first.TypeName != "动作" {
		t.Fatalf("first item wrong: %+v", first)
	}
	if first.Content != "一段简介 & 说明" {
		t.Fatalf("entity not decoded: %q", first.Content)
	}
}

func TestParseDetailXML(t *testing.T) {
	d, err := parseDetailXML([]byte(xmlDetailBody))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(d.Playlists) != 2 {
		t.Fatalf("playlists=%d want 2", len(d.Playlists))
	}
	if d.SourceCode != "m3u8" || len(d.Episodes) != 2 {
		t.Fatalf("preferred playlist wrong: code=%q episodes=%d", d.SourceCode, len(d.Episodes))
	}
	if d.Episodes[0].URL != "http://cdn/1.m3u8" {
		t.Fatalf("episode url=%q", d.Episodes[0].URL)
	}
}


