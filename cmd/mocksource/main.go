// Command mocksource is a tiny MacCMS-compatible server used for local
// end-to-end testing of the aggregator, resolver and media proxy.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:18090", "listen address")
	mediaDir := flag.String("media", "testmedia", "directory served at /media/")
	flag.Parse()

	mux := http.NewServeMux()
	mux.HandleFunc("/provide/vod", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch q.Get("ac") {
		case "detail":
			if ids := q.Get("ids"); ids != "" {
				writeDetail(w, r, ids)
				return
			}
			writeSearch(w, r, q.Get("wd"), q.Get("pg"))
		default:
			http.Error(w, "unsupported", http.StatusBadRequest)
		}
	})

	// HLS master + media + segments.
	// MacCMS XML endpoint (old-style RSS API) for format tests.
	mux.HandleFunc("/xml/provide/vod", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		base := "http://" + r.Host
		if ids := q.Get("ids"); ids != "" {
			fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?>
<rss version="5.1"><list page="1" pagecount="1"><video>
<id>%s</id><name>XML测试片</name><pic></pic><type>动作</type><year>2026</year>
<remarks>HD</remarks><des>xml 详情简介</des>
<dl><dd flag="m3u8">第01集$%s/hls/master.m3u8?ep=1#第02集$%s/hls/master.m3u8?ep=2</dd></dl>
</video></list></rss>`, ids, base, base)
			return
		}
		fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?>
<rss version="5.1"><list page="1" pagecount="1"><video>
<id>9001</id><name>XML测试片·%s</name><pic></pic><type>动作</type>
<remarks>HD</remarks><des>xml 搜索结果</des>
</video></list></rss>`, q.Get("wd"))
	})

	mux.HandleFunc("/hls/master.m3u8", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		fmt.Fprint(w, `#EXTM3U
#EXT-X-STREAM-INF:BANDWIDTH=2800000,RESOLUTION=1280x720,CODECS="avc1.4d401f,mp4a.40.2"
real.m3u8
`)
	})

	// Real, playable playlist that contains an injected ad break: 3 content
	// segments (ffmpeg), 2 ad segments (fake, different path + vast keyword),
	// then 2 more content segments. /api/proxy should strip the ad block.
	mux.HandleFunc("/hls/real.m3u8", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		base := "http://" + r.Host
		var b strings.Builder
		b.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:4\n#EXT-X-MEDIA-SEQUENCE:0\n")
		for i := 0; i < 2; i++ {
			b.WriteString("#EXTINF:4.0,\n")
			fmt.Fprintf(&b, "%s/media/seg%d.ts\n", base, i)
		}
		b.WriteString("#EXT-X-DISCONTINUITY\n#EXTINF:15.0,\n")
		fmt.Fprintf(&b, "%s/ads/vast/preroll1.ts\n", base)
		b.WriteString("#EXTINF:15.0,\n")
		fmt.Fprintf(&b, "%s/ads/vast/preroll2.ts\n", base)
		b.WriteString("#EXT-X-DISCONTINUITY\n#EXTINF:4.0,\n")
		fmt.Fprintf(&b, "%s/media/seg2.ts\n", base)
		b.WriteString("#EXT-X-ENDLIST\n")
		fmt.Fprint(w, b.String())
	})

	mux.HandleFunc("/hls/media.m3u8", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		base := "http://" + r.Host
		var b strings.Builder
		b.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:4\n#EXT-X-MEDIA-SEQUENCE:0\n")
		for i := 0; i < 3; i++ {
			b.WriteString("#EXTINF:4.0,\n")
			fmt.Fprintf(&b, "%s/hls/seg%d.ts\n", base, i)
		}
		// Ad break: different path + "vast" keyword, 15s segments.
		b.WriteString("#EXT-X-DISCONTINUITY\n")
		b.WriteString("#EXTINF:15.0,\n")
		fmt.Fprintf(&b, "%s/ads/vast/preroll1.ts\n", base)
		b.WriteString("#EXTINF:15.0,\n")
		fmt.Fprintf(&b, "%s/ads/vast/preroll2.ts\n", base)
		b.WriteString("#EXT-X-DISCONTINUITY\n")
		for i := 3; i < 6; i++ {
			b.WriteString("#EXTINF:4.0,\n")
			fmt.Fprintf(&b, "%s/hls/seg%d.ts\n", base, i)
		}
		b.WriteString("#EXT-X-ENDLIST\n")
		fmt.Fprint(w, b.String())
	})

	mux.HandleFunc("/ads/vast/", func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 64<<10)
		w.Header().Set("Content-Type", "video/mp2t")
		w.Header().Set("Content-Disposition", "inline")
		_, _ = w.Write(buf)
	})

	// --- mock danmaku backend (LogVar compatible) ---
	mux.HandleFunc("/dm/api/v2/search/episodes", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"errorCode": 0, "success": true,
			"animes": []map[string]any{{
				"animeId": 1, "animeTitle": "测试电影·详情",
				"episodes": []map[string]any{
					{"episodeId": 1, "episodeTitle": "第01集"},
					{"episodeId": 2, "episodeTitle": "第02集"},
				},
			}},
		})
	})
	mux.HandleFunc("/dm/api/v2/comment/", func(w http.ResponseWriter, r *http.Request) {
		var comments []map[string]any
		texts := []string{"前排打卡", "这个镜头绝了", "哈哈哈笑死", "名场面预定", "导演懂我", "刚看完回来二刷", "泪目", "bgm 好评", "细节拉满", "这里埋伏笔了", "画质真顶", "坐等更新", "台词好戳", "又来复习了", "666", "这段剪辑太丝滑"}
		colors := []string{"16777215", "16707842", "16777215", "16776960", "16777215"}
		for i := 1; i <= 60; i++ {
			t := float64((i%14)+1) + float64(i%7)/10
			comments = append(comments, map[string]any{
				"cid": i, "t": t, "m": texts[i%len(texts)],
				"p": fmt.Sprintf("%.2f,1,%s,[mock]", t, colors[i%len(colors)]),
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"count": len(comments), "comments": comments})
	})

	mux.HandleFunc("/hls/key.bin", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(make([]byte, 16))
	})

	mux.HandleFunc("/hls/", func(w http.ResponseWriter, r *http.Request) {
		// Fake TS segment: 256 KiB of deterministic bytes.
		name := strings.TrimPrefix(r.URL.Path, "/hls/")
		if !strings.HasSuffix(name, ".ts") {
			http.NotFound(w, r)
			return
		}
		buf := make([]byte, 256<<10)
		for i := range buf {
			buf[i] = byte(i % 251)
		}
		w.Header().Set("Content-Type", "video/mp2t")
		w.Header().Set("Accept-Ranges", "bytes")
		http.ServeContent(w, r, name, time.Now().Add(-time.Hour), strings.NewReader(string(buf)))
	})

	mux.Handle("/media/", http.StripPrefix("/media/", http.FileServer(http.Dir(*mediaDir))))

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "ok")
	})

	log.Printf("mocksource listening on %s (media dir: %s)", *addr, *mediaDir)
	if err := http.ListenAndServe(*addr, mux); err != nil {
		log.Fatal(err)
		os.Exit(1)
	}
}

func writeSearch(w http.ResponseWriter, r *http.Request, wd, pg string) {
	_ = pg
	base := "http://" + r.Host
	items := []map[string]any{
		{
			"vod_id": 1001, "vod_name": "测试电影·" + wd, "vod_pic": "/poster/1001.jpg",
			"type_name": "动作", "vod_remarks": "HD 1080P", "vod_year": "2026", "vod_area": "大陆",
			"vod_content": "用于本地联调 <b>测试</b> 的条目。", "vod_lang": "国语",
		},
		{
			"vod_id": 1002, "vod_name": "测试剧集·" + wd, "vod_pic": "",
			"type_name": "剧情", "vod_remarks": "更新至 06 集", "vod_year": "2026", "vod_area": "美国",
			"vod_content": "第二条测试数据。",
		},
	}
	out := map[string]any{"code": 1, "msg": "数据列表", "page": 1, "pagecount": 1, "limit": "20", "total": len(items), "list": items}
	_ = base
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func writeDetail(w http.ResponseWriter, r *http.Request, ids string) {
	base := "http://" + r.Host
	episodes := []string{}
	for i := 1; i <= 6; i++ {
		episodes = append(episodes, fmt.Sprintf("第%02d集$%s/hls/master.m3u8?ep=%d", i, base, i))
	}
	row := map[string]any{
		"vod_id":        ids,
		"vod_name":      "测试电影·详情",
		"vod_pic":       "",
		"vod_remarks":   "HD",
		"vod_year":      "2026",
		"vod_area":      "大陆",
		"vod_actor":     "张三,李四",
		"vod_director":  "王五",
		"vod_content":   "详情页测试数据。",
		"type_name":     "动作",
		"vod_lang":      "国语",
		"vod_play_from": "m3u8$$$mp4",
		"vod_play_url":  strings.Join(episodes, "#") + "$$$" + "正片$" + base + "/hls/master.m3u8?mp4=1",
	}
	out := map[string]any{"code": 1, "msg": "数据列表", "list": []any{row}}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}






