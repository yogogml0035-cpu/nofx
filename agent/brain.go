package agent

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"nofx/market"
	"nofx/provider/gatemcp"
	"nofx/safe"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Package-level seams defaulting to official Gate MCP & Gate API v4 public feeds.
var (
	brainFetchNews = func(ctx context.Context, limit int) ([]gatemcp.NewsItem, error) {
		return gatemcp.Shared().News(ctx, limit)
	}
	brainFetchOfficialAnnouncements = func(ctx context.Context, lang string, limit int) ([]market.GateOfficialAnnouncement, error) {
		return market.GetGateOfficialAnnouncementsContext(ctx, lang, limit)
	}
	brainFetchFearGreed = func(ctx context.Context) (*gatemcp.FearGreed, error) {
		return gatemcp.Shared().FearGreed(ctx)
	}
	brainFetchMacro = func(ctx context.Context) (*gatemcp.MacroContext, error) {
		return gatemcp.Shared().MacroContext(ctx)
	}
	brainFetchHotTopics = func(ctx context.Context, coin string, limit int) ([]gatemcp.HotTopic, error) {
		return gatemcp.Shared().HotTopics(ctx, coin, limit)
	}
)

// Brain handles proactive intelligence: signals, news, market briefs.
type Brain struct {
	agent             *Agent
	logger            *slog.Logger
	http              *http.Client
	stopCh            chan struct{}
	stopOnce          sync.Once
	recentSignals     sync.Map // debounce
	seenAnnouncements sync.Map // dedup for official Gate announcements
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
	annCutoff := time.Now().Add(-24 * time.Hour)
	b.seenAnnouncements.Range(func(key, value any) bool {
		if t, ok := value.(time.Time); ok && t.Before(annCutoff) {
			b.seenAnnouncements.Delete(key)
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
	} else {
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

			highImpact := d.ImpactLevel >= 4 || d.TotalScore >= 85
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
				if bc == 0 && brc == 0 && !highImpact {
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
			header := "News"
			if highImpact {
				header = "High-Impact News"
			}
			extra := ""
			if len(d.Tickers) > 0 {
				extra += "\n• Tickers: " + strings.Join(d.Tickers, ", ")
			}
			if d.Summary != "" && highImpact {
				extra += "\n• Summary: " + d.Summary
			}
			b.agent.notifyAll(fmt.Sprintf("%s *%s*\n\n%s\n\n• Source: %s\n• Sentiment: %s%s",
				emoji, header, d.Title, source, sentiment, extra))
		}
	}

	// Scan first-party Gate official announcements (delisting / maintenance / listing) when notifier channels are active.
	b.scanOfficialGateAnnouncements(ctx)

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

func (b *Brain) scanOfficialGateAnnouncements(ctx context.Context) {
	if b.agent == nil || b.agent.NotifyFunc == nil {
		return
	}
	anns, err := brainFetchOfficialAnnouncements(ctx, "en", 10)
	if err != nil {
		b.logger.Debug("gate official announcements fetch failed", "error", err)
		return
	}
	for _, a := range anns {
		if a.Category != "delisting" && a.Category != "maintenance" && a.Category != "listing" {
			continue
		}
		key := fmt.Sprintf("ann:%d:%s", a.ID, a.Title)
		if _, loaded := b.seenAnnouncements.LoadOrStore(key, time.Now()); loaded {
			continue
		}
		if a.PublishedAt > 0 {
			pub := time.Unix(a.PublishedAt, 0)
			if a.PublishedAt > 1e12 {
				pub = time.UnixMilli(a.PublishedAt)
			}
			if time.Since(pub) > 60*time.Minute {
				continue
			}
		}
		emoji := "📢"
		if a.Category == "delisting" {
			emoji = "🚨"
		} else if a.Category == "maintenance" {
			emoji = "⚠️"
		}
		b.agent.notifyAll(fmt.Sprintf("%s *Gate Official %s*\n\n%s\n%s",
			emoji, strings.ToUpper(a.Category), a.Title, a.URL))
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

	var extras []string
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var (
		fg     *gatemcp.FearGreed
		macro  *gatemcp.MacroContext
		topics []gatemcp.HotTopic
		wg     sync.WaitGroup
	)
	wg.Add(3)
	go func() { defer wg.Done(); fg, _ = brainFetchFearGreed(ctx) }()
	go func() { defer wg.Done(); macro, _ = brainFetchMacro(ctx) }()
	go func() { defer wg.Done(); topics, _ = brainFetchHotTopics(ctx, "BTC", 1) }()
	wg.Wait()

	if fg != nil && fg.Label != "" {
		extras = append(extras, fmt.Sprintf("• 恐惧贪婪: %.0f (%s)", fg.Value, fg.Label))
	}
	if macro != nil && len(macro.UpcomingEvents) > 0 {
		ev := macro.UpcomingEvents[0]
		tag := ""
		if ev.Imminent {
			tag = " [临近高波动]"
		}
		extras = append(extras, fmt.Sprintf("• 宏观日历: %s (%s, %.1f天后)%s", ev.EventName, ev.EventDate, ev.DaysAway, tag))
	}
	if len(topics) > 0 && strings.TrimSpace(topics[0].Summary) != "" {
		extras = append(extras, fmt.Sprintf("• BTC 热点[%s]: %s", topics[0].Direction, topics[0].Summary))
	}

	extraBlock := ""
	if len(extras) > 0 {
		extraBlock = "\n" + strings.Join(extras, "\n")
	}
	brief := fmt.Sprintf("%s\n\n• BTC: $%s (%s%%)\n• ETH: $%s (%s%%)%s\n\n_%s_",
		title, btcPrice, btcChg, ethPrice, ethChg, extraBlock, time.Now().Format("2006-01-02 15:04"))

	b.agent.notifyAll(brief)
}
