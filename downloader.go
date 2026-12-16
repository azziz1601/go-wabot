package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types/events"
)

const (
	maxVideoBytes = 60 * 1024 * 1024 // 60 MB
	maxAudioBytes = 30 * 1024 * 1024 // 30 MB
	maxImageBytes = 20 * 1024 * 1024 // 20 MB
	dlUserAgent   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/128.0.0.0 Safari/537.36"
)

var httpClient = &http.Client{Timeout: 60 * time.Second}

func downloadURLBytes(rawURL string, maxBytes int64, referer string) ([]byte, string, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", dlUserAgent)
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > maxBytes {
		return nil, "", fmt.Errorf("ukuran file melebihi batas %d MB", maxBytes/(1024*1024))
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("file kosong")
	}
	return data, resp.Header.Get("Content-Type"), nil
}

// --- TikTok (/tt) ---

func handleTikTokCommand(ctx context.Context, evt *events.Message, args []string) {
	if len(args) == 0 {
		replyQuote(evt, "Masukkan link TikTok.\nContoh: `/tt https://vt.tiktok.com/...`")
		return
	}
	targetURL := strings.TrimSpace(args[0])
	reactMsg(evt, "⏳")

	apiURL := "https://www.tikwm.com/api/?url=" + url.QueryEscape(targetURL) + "&hd=1"
	body, _, err := downloadURLBytes(apiURL, 4*1024*1024, "https://www.tikwm.com/")
	if err != nil {
		replyQuote(evt, "❌ Gagal mengambil data TikTok: "+err.Error())
		return
	}

	var parsed struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Title  string   `json:"title"`
			Play   string   `json:"play"`
			HDPlay string   `json:"hdplay"`
			Images []string `json:"images"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || parsed.Code != 0 {
		replyQuote(evt, "❌ TikTok gagal diproses: "+parsed.Msg)
		return
	}

	caption := strings.TrimSpace(parsed.Data.Title)
	if len(parsed.Data.Images) > 0 {
		for i, imgURL := range parsed.Data.Images {
			if i >= 10 {
				break
			}
			imgBytes, _, err := downloadURLBytes(imgURL, maxImageBytes, "https://www.tiktok.com/")
			if err != nil {
				continue
			}
			cap := ""
			if i == 0 {
				cap = caption
			}
			if err := sendImageMessage(ctx, evt.Info.Chat, imgBytes, "image/jpeg", cap, evt); err != nil {
				replyQuote(evt, "❌ Gagal kirim foto TikTok: "+err.Error())
				return
			}
		}
		reactMsg(evt, "✅")
		return
	}

	videoURL := parsed.Data.HDPlay
	if videoURL == "" {
		videoURL = parsed.Data.Play
	}
	if videoURL == "" {
		replyQuote(evt, "❌ Video TikTok tidak ditemukan.")
		return
	}
	vidBytes, _, err := downloadURLBytes(videoURL, maxVideoBytes, "https://www.tiktok.com/")
	if err != nil {
		replyQuote(evt, "❌ Gagal mengunduh video TikTok: "+err.Error())
		return
	}
	if err := sendVideoMessage(ctx, evt.Info.Chat, vidBytes, "video/mp4", caption, evt); err != nil {
		replyQuote(evt, "❌ Gagal mengirim video TikTok: "+err.Error())
		return
	}
	reactMsg(evt, "✅")
}

// --- Instagram (/ig) ---

var (
	reIGVideo   = regexp.MustCompile(`"video_url"\s*:\s*"([^"]+)"`)
	reIGDisplay = regexp.MustCompile(`"display_url"\s*:\s*"([^"]+)"`)
	reOGVideo   = regexp.MustCompile(`<meta[^>]+property=["']og:video["'][^>]+content=["']([^"']+)["']`)
	reOGImage   = regexp.MustCompile(`<meta[^>]+property=["']og:image["'][^>]+content=["']([^"']+)["']`)
)

func unescapeMediaURL(raw string) string {
	s := strings.ReplaceAll(raw, `\/`, `/`)
	s = strings.ReplaceAll(s, `\u0026`, `&`)
	s = strings.ReplaceAll(s, `\u003d`, `=`)
	return html.UnescapeString(s)
}

func handleInstagramCommand(ctx context.Context, evt *events.Message, args []string) {
	if len(args) == 0 {
		replyQuote(evt, "Masukkan link Instagram.\nContoh: `/ig https://www.instagram.com/reel/...`")
		return
	}
	targetURL := strings.TrimSpace(args[0])
	reactMsg(evt, "⏳")

	// Coba ambil halaman embed/web
	embedURL := strings.TrimRight(strings.Split(targetURL, "?")[0], "/") + "/embed/captioned/"
	htmlBytes, _, err := downloadURLBytes(embedURL, 4*1024*1024, "https://www.instagram.com/")
	if err != nil {
		htmlBytes, _, err = downloadURLBytes(targetURL, 4*1024*1024, "https://www.instagram.com/")
	}

	var videoURL, imageURL string
	if err == nil {
		page := string(htmlBytes)
		if m := reIGVideo.FindStringSubmatch(page); len(m) > 1 {
			videoURL = unescapeMediaURL(m[1])
		} else if m := reOGVideo.FindStringSubmatch(page); len(m) > 1 {
			videoURL = unescapeMediaURL(m[1])
		}
		if m := reIGDisplay.FindStringSubmatch(page); len(m) > 1 {
			imageURL = unescapeMediaURL(m[1])
		} else if m := reOGImage.FindStringSubmatch(page); len(m) > 1 {
			imageURL = unescapeMediaURL(m[1])
		}
	}

	if videoURL != "" {
		vidBytes, _, err := downloadURLBytes(videoURL, maxVideoBytes, "https://www.instagram.com/")
		if err == nil {
			if err := sendVideoMessage(ctx, evt.Info.Chat, vidBytes, "video/mp4", "", evt); err != nil {
				replyQuote(evt, "❌ Gagal kirim video IG: "+err.Error())
				return
			}
			reactMsg(evt, "✅")
			return
		}
	}

	// Fallback yt-dlp jika tersedia di VPS
	if vidBytes, err := ytdlpDownload(targetURL, "mp4"); err == nil {
		if err := sendVideoMessage(ctx, evt.Info.Chat, vidBytes, "video/mp4", "", evt); err != nil {
			replyQuote(evt, "❌ Gagal kirim video IG: "+err.Error())
			return
		}
		reactMsg(evt, "✅")
		return
	}

	if imageURL != "" {
		imgBytes, _, err := downloadURLBytes(imageURL, maxImageBytes, "https://www.instagram.com/")
		if err == nil {
			if err := sendImageMessage(ctx, evt.Info.Chat, imgBytes, "image/jpeg", "", evt); err != nil {
				replyQuote(evt, "❌ Gagal kirim foto IG: "+err.Error())
				return
			}
			reactMsg(evt, "✅")
			return
		}
	}

	replyQuote(evt, "❌ Gagal mengambil media Instagram. Pastikan postingan bersifat publik.")
}

// --- Facebook (/fb) ---

var (
	reFBHD    = regexp.MustCompile(`"(?:playable_url_quality_hd|browser_native_hd_url|hd_src)"\s*:\s*"(https:[^"]+)"`)
	reFBSD    = regexp.MustCompile(`"(?:playable_url|browser_native_sd_url|sd_src)"\s*:\s*"(https:[^"]+)"`)
	reFBCdn   = regexp.MustCompile(`(https:\\?/\\?/video-[a-z0-9-]+\.xx\.fbcdn\.net\\?/[^"\\]+\.mp4[^"\\]*)`)
)

func handleFacebookCommand(ctx context.Context, evt *events.Message, args []string) {
	if len(args) == 0 {
		replyQuote(evt, "Masukkan link Facebook.\nContoh: `/fb https://www.facebook.com/watch?v=...`")
		return
	}
	targetURL := strings.TrimSpace(args[0])
	reactMsg(evt, "⏳")

	req, err := http.NewRequest(http.MethodGet, targetURL, nil)
	if err == nil {
		req.Header.Set("User-Agent", "facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php)")
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		resp, err := httpClient.Do(req)
		if err == nil {
			defer resp.Body.Close()
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
			page := string(raw)

			var streamURL string
			if m := reFBHD.FindStringSubmatch(page); len(m) > 1 {
				streamURL = unescapeMediaURL(m[1])
			} else if m := reFBSD.FindStringSubmatch(page); len(m) > 1 {
				streamURL = unescapeMediaURL(m[1])
			} else if m := reFBCdn.FindStringSubmatch(page); len(m) > 1 {
				streamURL = unescapeMediaURL(m[1])
			}

			if streamURL != "" {
				if vidBytes, _, err := downloadURLBytes(streamURL, maxVideoBytes, "https://www.facebook.com/"); err == nil {
					if err := sendVideoMessage(ctx, evt.Info.Chat, vidBytes, "video/mp4", "", evt); err != nil {
						replyQuote(evt, "❌ Gagal kirim video FB: "+err.Error())
						return
					}
					reactMsg(evt, "✅")
					return
				}
			}
		}
	}

	if vidBytes, err := ytdlpDownload(targetURL, "mp4"); err == nil {
		if err := sendVideoMessage(ctx, evt.Info.Chat, vidBytes, "video/mp4", "", evt); err != nil {
			replyQuote(evt, "❌ Gagal kirim video FB: "+err.Error())
			return
		}
		reactMsg(evt, "✅")
		return
	}

	replyQuote(evt, "❌ Gagal mengunduh video Facebook.")
}

// --- YouTube (/yt & /ytmp3) ---

func extractYouTubeID(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err == nil {
		if v := u.Query().Get("v"); v != "" {
			return v
		}
		host := strings.ToLower(u.Host)
		p := strings.Trim(u.Path, "/")
		if strings.Contains(host, "youtu.be") && p != "" {
			return strings.Split(p, "/")[0]
		}
		for _, prefix := range []string{"shorts/", "embed/", "live/"} {
			if strings.HasPrefix(p, prefix) {
				return strings.Split(strings.TrimPrefix(p, prefix), "/")[0]
			}
		}
	}
	return ""
}

type ytPlayerResp struct {
	VideoDetails struct {
		Title string `json:"title"`
	} `json:"videoDetails"`
	StreamingData struct {
		Formats []struct {
			Itag          int    `json:"itag"`
			URL           string `json:"url"`
			MimeType      string `json:"mimeType"`
			ContentLength string `json:"contentLength"`
			QualityLabel  string `json:"qualityLabel"`
		} `json:"formats"`
		AdaptiveFormats []struct {
			Itag          int    `json:"itag"`
			URL           string `json:"url"`
			MimeType      string `json:"mimeType"`
			Bitrate       int    `json:"bitrate"`
			ContentLength string `json:"contentLength"`
		} `json:"adaptiveFormats"`
	} `json:"streamingData"`
}

func fetchYouTubePlayer(videoID string) (*ytPlayerResp, error) {
	clients := []map[string]any{
		{
			"clientName":    "ANDROID",
			"clientVersion": "19.29.37",
			"androidSdkVersion": 30,
			"hl":            "id",
			"gl":            "ID",
		},
		{
			"clientName":    "IOS",
			"clientVersion": "19.29.1",
			"deviceModel":   "iPhone14,3",
			"hl":            "id",
			"gl":            "ID",
		},
	}

	for _, c := range clients {
		payload, _ := json.Marshal(map[string]any{
			"videoId": videoID,
			"context": map[string]any{"client": c},
		})
		req, err := http.NewRequest(http.MethodPost, "https://www.youtube.com/youtubei/v1/player?prettyPrint=false", bytes.NewReader(payload))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "com.google.android.youtube/19.29.37 (Linux; U; Android 11) gzip")
		resp, err := httpClient.Do(req)
		if err != nil {
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		resp.Body.Close()

		var parsed ytPlayerResp
		if json.Unmarshal(body, &parsed) == nil && (len(parsed.StreamingData.Formats) > 0 || len(parsed.StreamingData.AdaptiveFormats) > 0) {
			return &parsed, nil
		}
	}
	return nil, fmt.Errorf("stream YouTube tidak tersedia")
}

func handleYouTubeCommand(ctx context.Context, evt *events.Message, args []string) {
	if len(args) == 0 {
		replyQuote(evt, "Masukkan link YouTube.\nContoh: `/yt https://youtu.be/...`")
		return
	}
	targetURL := strings.TrimSpace(args[0])
	reactMsg(evt, "⏳")

	if id := extractYouTubeID(targetURL); id != "" {
		if player, err := fetchYouTubePlayer(id); err == nil {
			var bestURL string
			for _, f := range player.StreamingData.Formats {
				if f.URL != "" && strings.Contains(f.MimeType, "video/mp4") {
					sz, _ := strconv.ParseInt(f.ContentLength, 10, 64)
					if sz == 0 || sz <= maxVideoBytes {
						bestURL = f.URL
						if f.QualityLabel == "720p" || f.QualityLabel == "360p" {
							break
						}
					}
				}
			}
			if bestURL != "" {
				if vidBytes, _, err := downloadURLBytes(bestURL, maxVideoBytes, "https://www.youtube.com/"); err == nil {
					if err := sendVideoMessage(ctx, evt.Info.Chat, vidBytes, "video/mp4", player.VideoDetails.Title, evt); err != nil {
						replyQuote(evt, "❌ Gagal kirim video YT: "+err.Error())
						return
					}
					reactMsg(evt, "✅")
					return
				}
			}
		}
	}

	if vidBytes, err := ytdlpDownload(targetURL, "mp4"); err == nil {
		if err := sendVideoMessage(ctx, evt.Info.Chat, vidBytes, "video/mp4", "", evt); err != nil {
			replyQuote(evt, "❌ Gagal kirim video YT: "+err.Error())
			return
		}
		reactMsg(evt, "✅")
		return
	}

	replyQuote(evt, "❌ Gagal mengunduh video YouTube. (Pasang `yt-dlp` di VPS sebagai fallback jika YouTube memblokir request langsung).")
}

func handleYtMp3Command(ctx context.Context, evt *events.Message, args []string) {
	if len(args) == 0 {
		replyQuote(evt, "Masukkan link YouTube.\nContoh: `/ytmp3 https://youtu.be/...`")
		return
	}
	targetURL := strings.TrimSpace(args[0])
	reactMsg(evt, "⏳")

	if id := extractYouTubeID(targetURL); id != "" {
		if player, err := fetchYouTubePlayer(id); err == nil {
			var bestURL string
			bestBitrate := -1
			for _, f := range player.StreamingData.AdaptiveFormats {
				if f.URL != "" && strings.HasPrefix(f.MimeType, "audio/mp4") {
					sz, _ := strconv.ParseInt(f.ContentLength, 10, 64)
					if (sz == 0 || sz <= maxAudioBytes) && f.Bitrate > bestBitrate {
						bestBitrate = f.Bitrate
						bestURL = f.URL
					}
				}
			}
			if bestURL != "" {
				if audBytes, _, err := downloadURLBytes(bestURL, maxAudioBytes, "https://www.youtube.com/"); err == nil {
					if err := sendAudioMessage(ctx, evt.Info.Chat, audBytes, "audio/mp4", false, evt); err != nil {
						replyQuote(evt, "❌ Gagal kirim audio YT: "+err.Error())
						return
					}
					reactMsg(evt, "✅")
					return
				}
			}
		}
	}

	if audBytes, err := ytdlpDownload(targetURL, "mp3"); err == nil {
		if err := sendAudioMessage(ctx, evt.Info.Chat, audBytes, "audio/mpeg", false, evt); err != nil {
			replyQuote(evt, "❌ Gagal kirim audio YT: "+err.Error())
			return
		}
		reactMsg(evt, "✅")
		return
	}

	replyQuote(evt, "❌ Gagal mengunduh audio YouTube.")
}

func ytdlpDownload(targetURL, format string) ([]byte, error) {
	bin, err := exec.LookPath("yt-dlp")
	if err != nil {
		return nil, err
	}
	tmpDir, err := os.MkdirTemp("", "gowabot-ytdlp-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	outTpl := filepath.Join(tmpDir, "out.%(ext)s")
	var args []string
	if format == "mp3" {
		args = []string{"-x", "--audio-format", "mp3", "--max-filesize", "30M", "-o", outTpl, targetURL}
	} else {
		args = []string{"-f", "mp4[filesize<60M]/best[ext=mp4]/best", "--max-filesize", "60M", "-o", outTpl, targetURL}
	}
	cmd := exec.Command(bin, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%v: %s", err, string(out))
	}
	matches, _ := filepath.Glob(filepath.Join(tmpDir, "out.*"))
	if len(matches) == 0 {
		return nil, fmt.Errorf("file output yt-dlp tidak ditemukan")
	}
	return os.ReadFile(matches[0])
}
