package reddit

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/LNA-DEV/ytdlp-nfo-server/internal/ytdlp"
)

type stubProvider struct {
	name, site string
	err        *Error
	post       *Post // what Post returns, instead of a post with only its id
	calls      int
}

func (s *stubProvider) Name() string { return s.name }
func (s *stubProvider) Site() string { return s.site }
func (s *stubProvider) List(context.Context, Query) (*Page, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return &Page{Posts: []Post{{ID: s.name}}}, nil
}
func (s *stubProvider) Post(_ context.Context, id, _ string) (*Post, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	if s.post != nil {
		return s.post, nil
	}
	return &Post{ID: id}, nil
}

func TestChain(t *testing.T) {
	now := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	cooldowns := map[string]time.Time{}
	newChain := func(ps ...Provider) *Chain {
		return &Chain{Providers: ps, Now: func() time.Time { return now }, DefaultCooldown: 30 * time.Minute,
			Cooldown: func(s string) time.Time { return cooldowns[s] }, SetCooldown: func(s string, u time.Time) { cooldowns[s] = u }}
	}
	ctx := context.Background()

	// Blocked falls through to the next provider.
	native := &stubProvider{name: "native", site: "reddit.com", err: &Error{Class: ytdlp.ClassBlocked, Reason: "blocked", Hint: HintBlocked}}
	arctic := &stubProvider{name: "arcticshift", site: "photon-reddit.com"}
	pg, name, err := newChain(native, arctic).List(ctx, Query{})
	if err != nil || name != "arcticshift" || pg.Posts[0].ID != "arcticshift" {
		t.Fatalf("fall through: %v %s", err, name)
	}
	post, name, err := newChain(native, arctic).Post(ctx, "abc", "")
	if err != nil || name != "arcticshift" || post.Provider != "arcticshift" {
		t.Fatalf("post: %v %s %+v", err, name, post)
	}

	// A permanent error stops the chain.
	native.err = &Error{Class: ytdlp.ClassPermanent, Reason: "banned"}
	arctic.calls = 0
	if _, _, err := newChain(native, arctic).List(ctx, Query{}); err == nil || err.Class != ytdlp.ClassPermanent || arctic.calls != 0 {
		t.Fatalf("permanent: %+v, arctic calls %d", err, arctic.calls)
	}

	// A rate limit sets the cooldown of the provider's site, and the
	// provider is skipped while it lasts. All failing: the first error,
	// with the providers tried in the hint.
	native.err = &Error{Class: ytdlp.ClassRateLimited, Reason: "429", RetryAfter: 2 * time.Minute}
	arctic.err = &Error{Class: ytdlp.ClassTransient, Reason: "5xx"}
	_, _, err = newChain(native, arctic).List(ctx, Query{})
	if err == nil || err.Class != ytdlp.ClassRateLimited || !cooldowns["reddit.com"].Equal(now.Add(2*time.Minute)) ||
		!strings.Contains(err.Hint, "Tried: native, arcticshift") {
		t.Fatalf("all failed: %+v %v", err, cooldowns)
	}
	native.calls = 0
	_, _, err = newChain(native, arctic).List(ctx, Query{})
	if native.calls != 0 || err.Class != ytdlp.ClassRateLimited {
		t.Fatalf("cooldown not respected: %d %+v", native.calls, err)
	}

	// An unsupported request is skipped without counting as an error.
	cooldowns = map[string]time.Time{}
	native.err = nil
	arctic.err = &Error{Class: ytdlp.ClassPermanent, Reason: "time only", Unsupported: true}
	if _, name, err := newChain(arctic, native).List(ctx, Query{}); err != nil || name != "native" {
		t.Fatalf("unsupported: %v %s", err, name)
	}
	if _, _, err := newChain(arctic).List(ctx, Query{}); err == nil || err.Reason != "time only" {
		t.Fatalf("only unsupported: %+v", err)
	}
	if _, _, err := newChain().List(ctx, Query{}); err == nil || err.Hint != HintNoProviders {
		t.Fatalf("no providers: %+v", err)
	}

	// The only provider that could serve it is paused: that is the reason,
	// with the time left, not the provider that can't.
	cooldowns["photon-reddit.com"] = now.Add(20 * time.Minute)
	native.err = &Error{Class: ytdlp.ClassPermanent, Reason: "native can't list a time range", Unsupported: true}
	_, _, err = newChain(native, arctic).List(ctx, Query{})
	if err == nil || err.Class != ytdlp.ClassRateLimited || err.Reason != "arcticshift is paused until 12:20" ||
		err.RetryAfter != 20*time.Minute {
		t.Fatalf("paused: %+v", err)
	}
}

// A blocked provider is paused: the next requests skip it and go to the
// next provider, and the skip keeps the cause.
func TestChainPausesBlockedProvider(t *testing.T) {
	now := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	cooldowns, causes := map[string]time.Time{}, map[string]*Error{}
	native := &stubProvider{name: "native", site: "reddit-native", err: &Error{Class: ytdlp.ClassBlocked, Reason: "a JavaScript check", Hint: HintChallenge}}
	arctic := &stubProvider{name: "arcticshift", site: "arctic-shift"}
	chain := &Chain{Providers: []Provider{native, arctic}, Now: func() time.Time { return now }, BlockedCooldown: 30 * time.Minute,
		Cooldown: func(s string) time.Time { return cooldowns[s] }, SetCooldown: func(s string, u time.Time) { cooldowns[s] = u },
		OnPause: func(s string, e *Error) { causes[s] = e }, PauseCause: func(s string) *Error { return causes[s] }}
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, name, err := chain.Post(ctx, "abc", ""); err != nil || name != "arcticshift" {
			t.Fatalf("post %d: %v %s", i, err, name)
		}
	}
	if native.calls != 1 || !cooldowns["reddit-native"].Equal(now.Add(30*time.Minute)) {
		t.Fatalf("native called %d times, paused until %v", native.calls, cooldowns["reddit-native"])
	}
	// With Arctic Shift down too, the cause of the pause stays the reason,
	// and the request is worth retrying once Arctic Shift is back.
	arctic.err = &Error{Class: ytdlp.ClassTransient, Reason: "HTTP 500"}
	_, _, err := chain.Post(ctx, "abc", "")
	if err == nil || err.Class != ytdlp.ClassTransient ||
		!strings.Contains(err.Reason, "paused until 12:30 after: a JavaScript check (arcticshift: HTTP 500)") ||
		!strings.HasPrefix(err.Hint, HintChallenge) {
		t.Fatalf("skipped cause: %+v", err)
	}
	arctic.err = &Error{Class: ytdlp.ClassAuthRequired, Reason: "withheld"}
	if _, _, err := chain.Post(ctx, "abc", ""); err == nil || err.Class != ytdlp.ClassBlocked {
		t.Fatalf("nothing temporary: %+v", err)
	}
}

// One provider can't read the page, the other is down for a while: the
// request fails with the first reason, but as temporary, so an item is
// retried and gets through once the other provider is back.
func TestChainTemporaryFailure(t *testing.T) {
	native := &stubProvider{name: "native", site: "reddit-native", err: &Error{Class: ytdlp.ClassExtractorBroken,
		Reason: "no posts found in Reddit's page", Hint: HintLayout}}
	arctic := &stubProvider{name: "arcticshift", site: "arctic-shift", err: &Error{Class: ytdlp.ClassTransient, Reason: "HTTP 503"}}
	chain := &Chain{Providers: []Provider{native, arctic}}
	_, _, err := chain.Post(context.Background(), "abc", "")
	if err == nil || err.Class != ytdlp.ClassTransient || err.Reason != "no posts found in Reddit's page (arcticshift: HTTP 503)" ||
		!strings.HasPrefix(err.Hint, HintLayout) {
		t.Fatalf("%+v", err)
	}
	arctic.err = &Error{Class: ytdlp.ClassRateLimited, Reason: "slow down", RetryAfter: time.Minute}
	if _, _, err := chain.Post(context.Background(), "abc", ""); err.Class != ytdlp.ClassRateLimited || err.RetryAfter != time.Minute {
		t.Fatalf("rate limit: %+v", err)
	}
}

// Native has the post but not its images: Arctic Shift supplies them.
func TestChainPostWithMedia(t *testing.T) {
	now := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	cooldowns := map[string]time.Time{}
	gallery := func(media ...Media) *Post { return &Post{ID: "abc", Kind: KindGallery, Media: media} }
	native := &stubProvider{name: "native", site: "reddit-native", post: gallery()}
	arctic := &stubProvider{name: "arcticshift", site: "arctic-shift", post: gallery(Media{MediaID: "m1"}, Media{MediaID: "m2"})}
	chain := &Chain{Providers: []Provider{native, arctic}, Now: func() time.Time { return now }, DefaultCooldown: 30 * time.Minute,
		Cooldown: func(s string) time.Time { return cooldowns[s] }, SetCooldown: func(s string, u time.Time) { cooldowns[s] = u }}
	ctx := context.Background()
	post, name, err := chain.PostWithMedia(ctx, "abc", "")
	if err != nil || name != "arcticshift" || len(post.Media) != 2 || post.Provider != "arcticshift" {
		t.Fatalf("%v %s %+v", err, name, post)
	}
	// Without downloading, the post as native has it is enough.
	if _, name, err := chain.Post(ctx, "abc", ""); err != nil || name != "native" {
		t.Fatalf("post: %v %s", err, name)
	}
	if len(cooldowns) != 0 {
		t.Fatalf("missing media paused a provider: %v", cooldowns)
	}

	// Nobody has the images, or Arctic Shift doesn't know the post.
	arctic.post = gallery()
	if post, _, err := chain.PostWithMedia(ctx, "abc", ""); post != nil || err == nil || err.Class != ytdlp.ClassUnknown || err.Reason != ReasonMediaMissing {
		t.Fatalf("no media: %+v %+v", post, err)
	}
	arctic.err = &Error{Class: ytdlp.ClassPermanent, Reason: "the post does not exist"}
	if _, _, err := chain.PostWithMedia(ctx, "abc", ""); err == nil || err.Class != ytdlp.ClassUnknown || err.Reason != ReasonMediaMissing {
		t.Fatalf("not archived: %+v", err)
	}

	// Arctic Shift is rate-limited, then paused: worth a retry after the
	// pause, but no rate limit of the site, which would stop other posts.
	arctic.err = &Error{Class: ytdlp.ClassRateLimited, Reason: "slow down", RetryAfter: 10 * time.Minute}
	for _, reason := range []string{"slow down", "arcticshift is paused until 12:10"} {
		_, _, err := chain.PostWithMedia(ctx, "abc", "")
		if err == nil || err.Class != ytdlp.ClassTransient || err.RetryAfter != 10*time.Minute ||
			err.Reason != ReasonMediaMissing+" (arcticshift: "+reason+")" {
			t.Fatalf("%s: %+v", reason, err)
		}
	}
}

func TestMediaMissing(t *testing.T) {
	for name, c := range map[string]struct {
		p    Post
		want bool
	}{
		"gallery without images": {Post{Kind: KindGallery}, true},
		"gallery":                {Post{Kind: KindGallery, Media: []Media{{MediaID: "a"}}}, false},
		"video without id":       {Post{Kind: KindVideo}, true},
		"video":                  {Post{Kind: KindVideo, VideoID: "v"}, false},
		"unknown kind":           {Post{}, true},
		"crosspost":              {Post{CrosspostParent: "x"}, false},
		"text":                   {Post{Kind: KindText}, false},
		"link":                   {Post{Kind: KindLink, Link: "https://example.com/"}, false},
		"removed gallery":        {Post{Kind: KindGallery, Removed: true}, false},
	} {
		if got := c.p.MediaMissing(); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
