package agent

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"nofx/provider/gatemcp"
	"nofx/safe"
	"strconv"
	"strings"
	"sync"
	"time"
)

// brainFetchNews is a package-level seam defaulting to official Gate MCP news feed.
var brainFetchNews = func(ctx context.Context, limit int) ([]gatemcp.NewsItem, error) {
	return gatemcp.Shared().News(ctx, limit)
}

// Brain handles proactive intelligence: signals, news, market briefs.
type Brain struct {
	agent         *Agent
	logger        *slog.Logger
	http          *http.Client
	stopCh        chan struct{}
	stopOnce      sync.Once
	recentSignals sync.Map // debounce
}

func NewBrain(agent *Agent, logger *slog.Logger) *Brain {
	return &Brain{
		agent:  agent,
		logger: logger,
		http:   &http.Client{Timeout: 15 * time.Second},
		stopCh: make(chan struct{}),
	}
}

func (b *Brain) Stop() {
	b.stopOnce.Do(func() {
		close(b.stopCh)
	})
}

// cleanStaleSignals removes debounce entries older than 30 minutes.
func (b *Brain) cleanStaleSignals() {
	cutoff := time.Now().Add(-30 * time.Minute)
	b.recentSignals.Range(func(key, value any) bool {
		if t, ok := value.(time.Time); ok && t.Before(cutoff) {
			b.recentSignals.Delete(key)
		}
		return true
	})
}

func (b *Brain) HandleSignal(sig Signal) {
	key := fmt.Sprintf("%s:%s", sig.Type, sig.Symbol)
	if v, ok := b.recentSignals.Load(key); ok {
		if time.Since(v.(time.Time)) < 10*time.Minute {
			return
		}
	}
	b.recentSignals.Store(key, time.Now())

	emoji := map[string]string{"info": "ℹ️", "warning": "⚠️", "critical": "🚨"}
	e := emoji[sig.Severity]
	if e == "" {
		e = "📊"
	}

	b.agent.notifyAll(fmt.Sprintf("%s *%s*\n\n%s", e, sig.Title, sig.Detail))
}

func (b *Brain) StartNewsScan(interval time.Duration) {
	seen := make(map[string]bool)
	seenOrder := make([]string, 0, 1024)
	safe.GoNamed("brain-news-scan", func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		cleanTick := 0
		for {
			select {
			case <-b.stopCh:
				return
			case <-ticker.C:
				b.scanNews(seen, &seenOrder)
				cleanTick++
				if cleanTick%6 == 0 { // every ~30 min
					b.cleanStaleSignals()
				}
			}
		}
	})
}

func (b *Brain) scanNews(seen map[string]bool, seenOrder *[]string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	items, err := brainFetchNews(ctx, 20)
	if err != nil {
		b.logger.Debug("gate mcp news fetch failed", "error", err)
		return
	}

	bullish := []string{"surge", "rally", "bullish", "breakout", "ath", "pump", "adoption"}
	bearish := []string{"crash", "dump", "bearish", "sell-off", "plunge", "hack", "ban", "fraud"}

	for _, d := range items {
		key := strings.TrimSpace(d.URL)
		if key == "" {
			key = strings.TrimSpace(d.Title)
		}
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		*seenOrder = append(*seenOrder, key)

		if d.PublishedAt > 0 {
			pubTime := time.Unix(d.PublishedAt, 0)
			if d.PublishedAt > 1e12 {
				pubTime = time.UnixMilli(d.PublishedAt)
			}
			if time.Since(pubTime) > 15*time.Minute {
				continue
			}
		}

		sentiment := strings.ToUpper(strings.TrimSpace(d.Sentiment))
		emoji := "📰"
		switch {
		case strings.Contains(sentiment, "BULL") || strings.Contains(sentiment, "POS"):
			sentiment = "BULLISH"
			emoji = "🟢"
		case strings.Contains(sentiment, "BEAR") || strings.Contains(sentiment, "NEG"):
			sentiment = "BEARISH"
			emoji = "🔴"
		default:
			lower := strings.ToLower(d.Title)
			bc, brc := 0, 0
			for _, w := range bullish {
				if strings.Contains(lower, w) {
					bc++
				}
			}
			for _, w := range bearish {
				if strings.Contains(lower, w) {
					brc++
				}
			}
			if bc == 0 && brc == 0 {
				continue
			}
			if bc > brc {
				emoji = "🟢"
				sentiment = "BULLISH"
			} else if brc > bc {
				emoji = "🔴"
				sentiment = "BEARISH"
			} else {
				sentiment = "NEUTRAL"
			}
		}

		source := strings.TrimSpace(d.Source)
		if source == "" {
			source = "Gate News"
		}
		b.agent.notifyAll(fmt.Sprintf("%s *News*\n\n%s\n\n• Source: %s\n• Sentiment: %s",
			emoji, d.Title, source, sentiment))
	}

	// Evict the oldest half when seen grows large so recent URLs stay deduped deterministically.
	if len(seen) > 1000 {
		half := len(seen) / 2
		for i := 0; i < half && i < len(*seenOrder); i++ {
			delete(seen, (*seenOrder)[i])
		}
		if half < len(*seenOrder) {
			*seenOrder = append((*seenOrder)[:0], (*seenOrder)[half:]...)
		} else {
			*seenOrder = (*seenOrder)[:0]
		}
	}
}

func (b *Brain) StartMarketBriefs(hours []int) {
	safe.GoNamed("brain-market-briefs", func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		sent := make(map[string]bool)
		for {
			select {
			case <-b.stopCh:
				return
			case now := <-ticker.C:
				key := now.Format("2006-01-02-15")
				for _, h := range hours {
					if now.Hour() == h && now.Minute() == 30 && !sent[key] {
						sent[key] = true
						b.sendBrief(h)
					}
				}
			}
		}
	})
}

func (b *Brain) sendBrief(hour int) {
	title := "☀️ *早间市场简报*"
	if hour >= 18 {
		title = "🌙 *晚间市场简报*"
	}

	// Fetch BTC/ETH prices for the brief（Gate 公开行情，D1）
	var btcPrice, ethPrice, btcChg, ethChg string
	for _, sym := range []string{"BTCUSDT", "ETHUSDT"} {
		ticker, err := assistantGetTicker(sym)
		if err != nil {
			continue
		}
		last := strconv.FormatFloat(ticker.Last, 'f', -1, 64)
		chg := strconv.FormatFloat(ticker.ChangePercent24h, 'f', 2, 64)
		if sym == "BTCUSDT" {
			btcPrice, btcChg = last, chg
		}
		if sym == "ETHUSDT" {
			ethPrice, ethChg = last, chg
		}
	}

	brief := fmt.Sprintf("%s\n\n• BTC: $%s (%s%%)\n• ETH: $%s (%s%%)\n\n_%s_",
		title, btcPrice, btcChg, ethPrice, ethChg, time.Now().Format("2006-01-02 15:04"))

	b.agent.notifyAll(brief)
}
