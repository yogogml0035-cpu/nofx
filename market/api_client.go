package market

import (
	"log"
	"net/http"
	"nofx/hook"
	"sync"
	"time"
)

// APIClient 行情 HTTP 客户端（Gate 公开行情），供 market 包内部各数据源共用。
type APIClient struct {
	client *http.Client
}

var (
	sharedHTTPClientOnce sync.Once
	sharedHTTPClient     *http.Client
)

func defaultMarketHTTPClient() *http.Client {
	sharedHTTPClientOnce.Do(func() {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.MaxIdleConns = 64
		transport.MaxIdleConnsPerHost = 16
		transport.IdleConnTimeout = 90 * time.Second
		sharedHTTPClient = &http.Client{
			Timeout:   20 * time.Second,
			Transport: transport,
		}
	})
	return sharedHTTPClient
}

func NewAPIClient() *APIClient {
	client := defaultMarketHTTPClient()

	hookRes := hook.HookExec[hook.SetHttpClientResult](hook.SET_HTTP_CLIENT, client)
	if hookRes != nil && hookRes.Error() == nil && hookRes.GetResult() != nil {
		log.Printf("Using HTTP client set by Hook")
		client = hookRes.GetResult()
	}

	return &APIClient{
		client: client,
	}
}
