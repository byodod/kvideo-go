package health

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"kvideo/internal/model"
	"kvideo/internal/source"
)

func TestChecksNeedAnActiveRequest(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"code":1,"pagecount":1,"list":[]}`)
	}))
	defer upstream.Close()
	check := NewProber(source.NewClient(), NewScorer(), time.Minute, time.Second, "测试", 2, nil)
	sources := []model.Source{
		{ID: "a", BaseURL: upstream.URL},
		{ID: "b", BaseURL: upstream.URL},
		{ID: "c", BaseURL: upstream.URL},
		{ID: "disabled", BaseURL: upstream.URL, Probe: &model.SourceProbe{Disabled: true}},
	}
	if calls.Load() != 0 {
		t.Fatal("source was checked without a request")
	}
	if checked := check.Check(t.Context(), sources); checked != 2 || calls.Load() != 2 {
		t.Fatalf("first check: tested=%d requests=%d", checked, calls.Load())
	}
	if check.Check(t.Context(), sources) != 0 || calls.Load() != 2 {
		t.Fatal("a second request bypassed the global cooldown")
	}
	check.nextBatch = time.Now().Add(-time.Second)
	if checked := check.Check(t.Context(), sources); checked != 1 || calls.Load() != 3 {
		t.Fatalf("remaining due sources: tested=%d requests=%d", checked, calls.Load())
	}
}
