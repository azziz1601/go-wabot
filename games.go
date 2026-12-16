package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/types/events"
)

//go:embed assets/games/*.json
var gameAssets embed.FS

type quizItem struct {
	Question string
	Answer   string
	Extra    string
	ImgURL   string
}

type familyItem struct {
	Question string   `json:"soal"`
	Answers  []string `json:"jawaban"`
}

var (
	gameDatasetsOnce sync.Once
	familyData       []familyItem
	quizDatasets     = map[string][]quizItem{}
)

func initGameDatasets() {
	gameDatasetsOnce.Do(func() {
		if raw, err := gameAssets.ReadFile("assets/games/family100.json"); err == nil {
			_ = json.Unmarshal(raw, &familyData)
		}

		loadQA := func(key, file, qField, aField, extraField, imgField string) {
			raw, err := gameAssets.ReadFile("assets/games/" + file)
			if err != nil {
				return
			}
			var rows []map[string]any
			if json.Unmarshal(raw, &rows) != nil {
				return
			}
			out := make([]quizItem, 0, len(rows))
			for _, r := range rows {
				q, _ := r[qField].(string)
				a, _ := r[aField].(string)
				ex, _ := r[extraField].(string)
				im, _ := r[imgField].(string)
				if strings.TrimSpace(a) == "" {
					continue
				}
				out = append(out, quizItem{
					Question: strings.TrimSpace(q),
					Answer:   strings.TrimSpace(a),
					Extra:    strings.TrimSpace(ex),
					ImgURL:   strings.TrimSpace(im),
				})
			}
			quizDatasets[key] = out
		}

		loadQA("asahotak", "asahotak.json", "soal", "jawaban", "", "")
		loadQA("caklontong", "caklontong.json", "soal", "jawaban", "deskripsi", "")
		loadQA("lengkapikalimat", "lengkapikalimat.json", "soal", "jawaban", "", "")
		loadQA("siapakahaku", "siapakahaku.json", "soal", "jawaban", "", "")
		loadQA("susunkata", "susunkata.json", "soal", "jawaban", "tipe", "")
		loadQA("tebakkata", "tebakkata.json", "soal", "jawaban", "", "")
		loadQA("tebaktebakan", "tebaktebakan.json", "soal", "jawaban", "", "")
		loadQA("tebakkimia", "tebakkimia.json", "unsur", "lambang", "", "")
		loadQA("tebakgambar", "tebakgambar.json", "", "jawaban", "deskripsi", "img")
		loadQA("tebakbendera", "tebakbendera.json", "", "name", "flag", "img")
	})
}

// --- Persistent Scores ---

type ScoreManager struct {
	path   string
	mu     sync.Mutex
	scores map[string]int
}

func NewScoreManager(path string) *ScoreManager {
	sm := &ScoreManager{path: path, scores: map[string]int{}}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &sm.scores)
	}
	return sm
}

func (s *ScoreManager) Add(user string, delta int) int {
	user = normalizeDigits(user)
	if user == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scores[user] += delta
	if s.scores[user] < 0 {
		s.scores[user] = 0
	}
	s.saveLocked()
	return s.scores[user]
}

func (s *ScoreManager) Get(user string) int {
	user = normalizeDigits(user)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scores[user]
}

func (s *ScoreManager) Top(limit int) []struct {
	User  string
	Score int
} {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := make([]struct {
		User  string
		Score int
	}, 0, len(s.scores))
	for u, sc := range s.scores {
		list = append(list, struct {
			User  string
			Score int
		}{u, sc})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Score > list[j].Score })
	if len(list) > limit {
		list = list[:limit]
	}
	return list
}

func (s *ScoreManager) saveLocked() {
	data, _ := json.MarshalIndent(s.scores, "", "  ")
	_ = os.WriteFile(s.path, data, 0o600)
}

func (s *ScoreManager) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scores = map[string]int{}
	s.saveLocked()
}

// --- Active Game Sessions ---

type activeGame struct {
	Kind       string // quiz, family100, bomb, minesweeper, hangman, angka, suit, blackjack, ww
	StartedAt  time.Time
	Question   string
	Answer     string
	Extra      string
	Answers    []string
	Found      map[int]string
	Mines      map[int]bool
	Opened     map[int]bool
	Word       string
	Guessed    map[rune]bool
	Mistakes   int
	TargetNum  int
	Tries      int
	Opponent   string
	Creator    string
	PlayerHand []int
	DealerHand []int
	Deck       []int
	WWPlayers  []string
	WWRoles    map[string]string
	WWAlive    map[string]bool
	WWPhase    string // lobby, night, day
}

var (
	gamesMu     sync.Mutex
	activeGames = map[string]*activeGame{}
	gameScores  *ScoreManager
)

func handleGameCommand(ctx context.Context, evt *events.Message, cmd string, args []string) bool {
	initGameDatasets()
	if gameScores == nil {
		gameScores = NewScoreManager("game_scores.json")
	}
	chatKey := evt.Info.Chat.String()
	senderPhone := resolveSenderPhone(evt.Info.Sender).User

	switch cmd {
	case "poin", "point", "score", "skor":
		pts := gameScores.Get(senderPhone)
		replyQuote(evt, fmt.Sprintf("🏆 Poin @%s saat ini: *%d*", senderPhone, pts))
		return true

	case "top", "leaderboard", "lb":
		top := gameScores.Top(10)
		if len(top) == 0 {
			replyQuote(evt, "Belum ada skor game tercatat.")
			return true
		}
		var sb strings.Builder
		sb.WriteString("🏆 *LEADERBOARD POIN*\n────────────────\n")
		for i, item := range top {
			sb.WriteString(fmt.Sprintf("%d. @%s — *%d* poin\n", i+1, item.User, item.Score))
		}
		replyQuote(evt, sb.String())
		return true

	case "nyerah", "surrender", "skip":
		gamesMu.Lock()
		g, ok := activeGames[chatKey]
		if ok {
			delete(activeGames, chatKey)
		}
		gamesMu.Unlock()
		if !ok {
			replyQuote(evt, "Tidak ada game aktif di chat ini.")
			return true
		}
		if g.Kind == "family100" {
			replyQuote(evt, "🏳️ Menyerah!\nSemua jawaban:\n• "+strings.Join(g.Answers, "\n• "))
		} else if g.Answer != "" {
			replyQuote(evt, "🏳️ Menyerah! Jawaban yang benar: *"+g.Answer+"*")
		} else if g.Word != "" {
			replyQuote(evt, "🏳️ Menyerah! Katanya: *"+g.Word+"*")
		} else if g.TargetNum > 0 {
			replyQuote(evt, fmt.Sprintf("🏳️ Menyerah! Angkanya: *%d*", g.TargetNum))
		} else {
			replyQuote(evt, "🏳️ Game diakhiri.")
		}
		return true

	case "hint", "cl", "clue":
		gamesMu.Lock()
		g, ok := activeGames[chatKey]
		gamesMu.Unlock()
		if !ok {
			replyQuote(evt, "Tidak ada game aktif di chat ini.")
			return true
		}
		if g.Answer != "" {
			replyQuote(evt, "💡 Hint: `"+makeHint(g.Answer)+"`")
		} else if g.Kind == "family100" && len(g.Answers) > 0 {
			for i, ans := range g.Answers {
				if _, found := g.Found[i]; !found {
					replyQuote(evt, "💡 Hint salah satu jawaban: `"+makeHint(ans)+"`")
					return true
				}
			}
			replyQuote(evt, "Semua jawaban sudah ketemu!")
		} else {
			replyQuote(evt, "Game ini tidak memiliki hint.")
		}
		return true

	case "family100", "f100":
		if len(familyData) == 0 {
			replyQuote(evt, "Dataset family100 kosong.")
			return true
		}
		item := familyData[rand.IntN(len(familyData))]
		gamesMu.Lock()
		activeGames[chatKey] = &activeGame{
			Kind:      "family100",
			StartedAt: time.Now(),
			Question:  item.Question,
			Answers:   item.Answers,
			Found:     map[int]string{},
		}
		gamesMu.Unlock()
		replyQuote(evt, fmt.Sprintf("🎯 *FAMILY 100*\nSoal: %s\nTotal jawaban: *%d*\n\n_Ketik jawaban langsung di chat! Gunakan `/nyerah` atau `/hint`._", item.Question, len(item.Answers)))
		return true

	case "asahotak", "caklontong", "lengkapikalimat", "siapakahaku", "susunkata", "tebakkata", "tebaktebakan", "tebakkimia", "tebakgambar", "tebakbendera":
		list := quizDatasets[cmd]
		if len(list) == 0 {
			replyQuote(evt, "Dataset game "+cmd+" kosong.")
			return true
		}
		item := list[rand.IntN(len(list))]
		gamesMu.Lock()
		activeGames[chatKey] = &activeGame{
			Kind:      "quiz",
			StartedAt: time.Now(),
			Question:  item.Question,
			Answer:    item.Answer,
			Extra:     item.Extra,
		}
		gamesMu.Unlock()

		title := strings.ToUpper(cmd)
		prompt := ""
		switch cmd {
		case "tebakkimia":
			prompt = fmt.Sprintf("⚗️ *%s*\nApa lambang kimia dari unsur: *%s*?", title, item.Question)
		case "susunkata":
			prompt = fmt.Sprintf("🔤 *%s* (%s)\nSusun huruf: `%s`", title, item.Extra, item.Question)
		case "tebakgambar":
			prompt = fmt.Sprintf("🖼️ *TEBAK GAMBAR*\nTebak kalimat dari gambar ini!\n_Ketik jawaban langsung di chat._")
		case "tebakbendera":
			prompt = fmt.Sprintf("🏳️ *TEBAK BENDERA*\nNegara apakah ini?\n_Ketik jawaban langsung di chat._")
		default:
			prompt = fmt.Sprintf("❓ *%s*\n%s\n\n_Ketik jawaban langsung di chat! `/hint` untuk bantuan._", title, item.Question)
		}

		if item.ImgURL != "" {
			if imgBytes, _, err := downloadURLBytes(item.ImgURL, maxImageBytes, ""); err == nil {
				if err := sendImageMessage(ctx, evt.Info.Chat, imgBytes, "image/png", prompt, evt); err == nil {
					return true
				}
			}
			prompt += "\nURL Gambar: " + item.ImgURL
		}
		replyQuote(evt, prompt)
		return true

	case "bomb":
		bombs := map[int]bool{}
		for len(bombs) < 2 {
			bombs[rand.IntN(9)+1] = true
		}
		gamesMu.Lock()
		activeGames[chatKey] = &activeGame{
			Kind:      "bomb",
			StartedAt: time.Now(),
			Mines:     bombs,
			Opened:    map[int]bool{},
		}
		gamesMu.Unlock()
		replyQuote(evt, renderBombBoard(bombs, map[int]bool{}, false)+"\n\nPilih angka `1-9` langsung di chat! Hindari 2 bom.")
		return true

	case "minesweeper", "ms":
		mines := map[int]bool{}
		for len(mines) < 5 {
			mines[rand.IntN(25)+1] = true
		}
		gamesMu.Lock()
		activeGames[chatKey] = &activeGame{
			Kind:      "minesweeper",
			StartedAt: time.Now(),
			Mines:     mines,
			Opened:    map[int]bool{},
		}
		gamesMu.Unlock()
		replyQuote(evt, renderMinesweeper(mines, map[int]bool{}, false)+"\n\nKetik angka `1-25` langsung di chat untuk membuka kotak (ada 5 ranjau).")
		return true

	case "hangman":
		words := []string{"INDONESIA", "WHATSAPP", "KOMPUTER", "GOLANG", "ALGORITMA", "PROGRAMMER", "TERMINAL", "INTERNET", "DATABASE", "KEAMANAN"}
		if list := quizDatasets["tebakkata"]; len(list) > 0 {
			for i := 0; i < 10; i++ {
				cand := strings.ToUpper(strings.TrimSpace(list[rand.IntN(len(list))].Answer))
				if len(cand) >= 4 && len(cand) <= 12 && !strings.Contains(cand, " ") {
					words = append(words, cand)
					break
				}
			}
		}
		word := words[rand.IntN(len(words))]
		gamesMu.Lock()
		activeGames[chatKey] = &activeGame{
			Kind:      "hangman",
			StartedAt: time.Now(),
			Word:      word,
			Guessed:   map[rune]bool{},
		}
		gamesMu.Unlock()
		replyQuote(evt, renderHangman(word, map[rune]bool{}, 0)+"\n\nKetik 1 huruf (a-z) langsung di chat!")
		return true

	case "angka", "tebakangka":
		target := rand.IntN(100) + 1
		gamesMu.Lock()
		activeGames[chatKey] = &activeGame{
			Kind:      "angka",
			StartedAt: time.Now(),
			TargetNum: target,
		}
		gamesMu.Unlock()
		replyQuote(evt, "🔢 *TEBAK ANGKA (1 - 100)*\nAku memikirkan angka antara 1 sampai 100.\nKetik tebakanmu langsung di chat!")
		return true

	case "slot":
		symbols := []string{"🍒", "🍋", "🍇", "💎", "7️⃣"}
		a, b, c := symbols[rand.IntN(len(symbols))], symbols[rand.IntN(len(symbols))], symbols[rand.IntN(len(symbols))]
		delta := -5
		msg := "Coba lagi!"
		if a == b && b == c {
			delta = 100
			msg = "🎉 JACKPOT! (+100 poin)"
		} else if a == b || b == c || a == c {
			delta = 25
			msg = "✨ Lumayan! (+25 poin)"
		} else {
			msg = "😢 Kalah (-5 poin)"
		}
		total := gameScores.Add(senderPhone, delta)
		replyQuote(evt, fmt.Sprintf("🎰 *SLOT*\n[ %s | %s | %s ]\n%s\nPoin kamu: *%d*", a, b, c, msg, total))
		return true

	case "suit":
		if len(args) > 0 {
			choice := strings.ToLower(args[0])
			if choice == "batu" || choice == "gunting" || choice == "kertas" {
				botChoices := []string{"batu", "gunting", "kertas"}
				botC := botChoices[rand.IntN(3)]
				res := suitOutcome(choice, botC)
				replyQuote(evt, fmt.Sprintf("✊✌️✋ *SUIT*\nKamu: *%s* vs Bot: *%s*\n%s", choice, botC, res))
				return true
			}
			opp := extractTargetPhone(evt, args[0])
			if opp != "" {
				gamesMu.Lock()
				activeGames[chatKey] = &activeGame{
					Kind:      "suit",
					StartedAt: time.Now(),
					Creator:   senderPhone,
					Opponent:  opp,
				}
				gamesMu.Unlock()
				replyQuote(evt, fmt.Sprintf("✊✌️✋ *SUIT PvP*\n@%s menantang @%s!\nKetik `/suit batu|gunting|kertas` atau balas langsung.", senderPhone, opp))
				return true
			}
		}
		replyQuote(evt, "Gunakan: `/suit batu|gunting|kertas` atau `/suit @user`")
		return true

	case "blackjack", "bj":
		deck := make([]int, 0, 52)
		for s := 0; s < 4; s++ {
			for v := 1; v <= 13; v++ {
				val := v
				if val > 10 {
					val = 10
				}
				deck = append(deck, val)
			}
		}
		rand.Shuffle(len(deck), func(i, j int) { deck[i], deck[j] = deck[j], deck[i] })
		ph := []int{deck[0], deck[2]}
		dh := []int{deck[1], deck[3]}
		deck = deck[4:]

		gamesMu.Lock()
		activeGames[chatKey] = &activeGame{
			Kind:       "blackjack",
			StartedAt:  time.Now(),
			Creator:    senderPhone,
			PlayerHand: ph,
			DealerHand: dh,
			Deck:       deck,
		}
		gamesMu.Unlock()
		replyQuote(evt, fmt.Sprintf("🃏 *BLACKJACK*\nKartumu: %v (Total: *%d*)\nKartu Dealer: [%d, ?]\n\nKetik `hit` untuk ambil kartu atau `stand` untuk berhenti.", ph, bjSum(ph), dh[0]))
		return true

	case "ww", "werewolf":
		return handleWerewolfCommand(evt, args, senderPhone, chatKey)
	}
	return false
}

func handleGameChatAnswer(evt *events.Message, text string) bool {
	if gameScores == nil {
		gameScores = NewScoreManager("game_scores.json")
	}
	chatKey := evt.Info.Chat.String()
	gamesMu.Lock()
	g, ok := activeGames[chatKey]
	if !ok {
		gamesMu.Unlock()
		return false
	}

	senderPhone := resolveSenderPhone(evt.Info.Sender).User
	clean := strings.TrimSpace(text)
	lower := strings.ToLower(clean)

	switch g.Kind {
	case "quiz":
		if strings.EqualFold(clean, g.Answer) {
			delete(activeGames, chatKey)
			gamesMu.Unlock()
			total := gameScores.Add(senderPhone, 15)
			extra := ""
			if g.Extra != "" {
				extra = "\n_" + g.Extra + "_"
			}
			replyQuote(evt, fmt.Sprintf("🎉 *BENAR!*\nJawaban: *%s*%s\n+15 poin untuk @%s (Total: %d)", g.Answer, extra, senderPhone, total))
			return true
		}
		gamesMu.Unlock()
		return false

	case "family100":
		matchedIdx := -1
		for i, ans := range g.Answers {
			if _, already := g.Found[i]; !already && strings.EqualFold(clean, ans) {
				matchedIdx = i
				break
			}
		}
		if matchedIdx < 0 {
			gamesMu.Unlock()
			return false
		}
		g.Found[matchedIdx] = senderPhone
		total := gameScores.Add(senderPhone, 10)
		allFound := len(g.Found) == len(g.Answers)
		if allFound {
			delete(activeGames, chatKey)
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("✅ Benar @%s! (+10 poin, total: %d)\n\n*%s*\n", senderPhone, total, g.Question))
		for i, ans := range g.Answers {
			if finder, ok := g.Found[i]; ok {
				sb.WriteString(fmt.Sprintf("%d. *%s* (@%s)\n", i+1, ans, finder))
			} else {
				sb.WriteString(fmt.Sprintf("%d. ...\n", i+1))
			}
		}
		if allFound {
			sb.WriteString("\n🎊 Semua jawaban sudah ditemukan!")
		}
		gamesMu.Unlock()
		replyQuote(evt, sb.String())
		return true

	case "bomb":
		num, err := strconv.Atoi(clean)
		if err != nil || num < 1 || num > 9 {
			gamesMu.Unlock()
			return false
		}
		if g.Opened[num] {
			gamesMu.Unlock()
			replyQuote(evt, "Kotak itu sudah dibuka!")
			return true
		}
		g.Opened[num] = true
		if g.Mines[num] {
			delete(activeGames, chatKey)
			board := renderBombBoard(g.Mines, g.Opened, true)
			gamesMu.Unlock()
			replyQuote(evt, board+"\n\n💥 *DUAR!* Kamu kena bom! Game berakhir.")
			return true
		}
		if len(g.Opened) >= 7 {
			delete(activeGames, chatKey)
			board := renderBombBoard(g.Mines, g.Opened, true)
			gamesMu.Unlock()
			total := gameScores.Add(senderPhone, 50)
			replyQuote(evt, board+fmt.Sprintf("\n\n🎉 *MENANG!* Semua kotak aman terbuka! +50 poin (Total: %d)", total))
			return true
		}
		board := renderBombBoard(g.Mines, g.Opened, false)
		gamesMu.Unlock()
		replyQuote(evt, board+"\nAman! Pilih angka berikutnya (1-9).")
		return true

	case "minesweeper":
		num, err := strconv.Atoi(clean)
		if err != nil || num < 1 || num > 25 {
			gamesMu.Unlock()
			return false
		}
		if g.Opened[num] {
			gamesMu.Unlock()
			replyQuote(evt, "Kotak sudah dibuka.")
			return true
		}
		g.Opened[num] = true
		if g.Mines[num] {
			delete(activeGames, chatKey)
			board := renderMinesweeper(g.Mines, g.Opened, true)
			gamesMu.Unlock()
			replyQuote(evt, board+"\n\n💣 *BOOM!* Kamu menginjak ranjau.")
			return true
		}
		if len(g.Opened) >= 20 {
			delete(activeGames, chatKey)
			board := renderMinesweeper(g.Mines, g.Opened, true)
			gamesMu.Unlock()
			total := gameScores.Add(senderPhone, 80)
			replyQuote(evt, board+fmt.Sprintf("\n\n🏆 *MENANG!* Semua 20 kotak aman terbuka! +80 poin (Total: %d)", total))
			return true
		}
		board := renderMinesweeper(g.Mines, g.Opened, false)
		gamesMu.Unlock()
		replyQuote(evt, board+"\nAman! Lanjut pilih 1-25.")
		return true

	case "hangman":
		runes := []rune(strings.ToUpper(clean))
		if len(runes) != 1 || runes[0] < 'A' || runes[0] > 'Z' {
			gamesMu.Unlock()
			return false
		}
		ch := runes[0]
		if g.Guessed[ch] {
			gamesMu.Unlock()
			replyQuote(evt, fmt.Sprintf("Huruf `%c` sudah pernah ditebak.", ch))
			return true
		}
		g.Guessed[ch] = true
		if !strings.ContainsRune(g.Word, ch) {
			g.Mistakes++
		}
		won := true
		for _, r := range g.Word {
			if !g.Guessed[r] {
				won = false
				break
			}
		}
		if won {
			delete(activeGames, chatKey)
			board := renderHangman(g.Word, g.Guessed, g.Mistakes)
			gamesMu.Unlock()
			total := gameScores.Add(senderPhone, 30)
			replyQuote(evt, board+fmt.Sprintf("\n\n🎉 *MENANG!* Katanya: *%s*\n+30 poin (Total: %d)", g.Word, total))
			return true
		}
		if g.Mistakes >= 6 {
			delete(activeGames, chatKey)
			board := renderHangman(g.Word, g.Guessed, g.Mistakes)
			gamesMu.Unlock()
			replyQuote(evt, board+fmt.Sprintf("\n\n💀 *KALAH!* Jawaban yang benar: *%s*", g.Word))
			return true
		}
		board := renderHangman(g.Word, g.Guessed, g.Mistakes)
		gamesMu.Unlock()
		replyQuote(evt, board)
		return true

	case "angka":
		num, err := strconv.Atoi(clean)
		if err != nil || num < 1 || num > 100 {
			gamesMu.Unlock()
			return false
		}
		g.Tries++
		if num == g.TargetNum {
			tries := g.Tries
			delete(activeGames, chatKey)
			gamesMu.Unlock()
			total := gameScores.Add(senderPhone, 25)
			replyQuote(evt, fmt.Sprintf("🎉 *TEPAT!* Angkanya adalah *%d* (dalam %d percobaan).\n+25 poin (Total: %d)", num, tries, total))
			return true
		}
		hint := "Terlalu *kecil*!"
		if num > g.TargetNum {
			hint = "Terlalu *besar*!"
		}
		gamesMu.Unlock()
		replyQuote(evt, fmt.Sprintf("%s (Percobaan ke-%d)", hint, g.Tries))
		return true

	case "blackjack":
		if senderPhone != g.Creator {
			gamesMu.Unlock()
			return false
		}
		if lower == "hit" {
			if len(g.Deck) > 0 {
				g.PlayerHand = append(g.PlayerHand, g.Deck[0])
				g.Deck = g.Deck[1:]
			}
			sum := bjSum(g.PlayerHand)
			if sum > 21 {
				ph := append([]int(nil), g.PlayerHand...)
				delete(activeGames, chatKey)
				gamesMu.Unlock()
				replyQuote(evt, fmt.Sprintf("🃏 Kartumu: %v (Total: *%d*)\n💥 *BUST!* Kamu kalah.", ph, sum))
				return true
			}
			ph := append([]int(nil), g.PlayerHand...)
			gamesMu.Unlock()
			replyQuote(evt, fmt.Sprintf("🃏 Kartumu: %v (Total: *%d*)\nKetik `hit` atau `stand`.", ph, sum))
			return true
		}
		if lower == "stand" {
			for bjSum(g.DealerHand) < 17 && len(g.Deck) > 0 {
				g.DealerHand = append(g.DealerHand, g.Deck[0])
				g.Deck = g.Deck[1:]
			}
			ps := bjSum(g.PlayerHand)
			ds := bjSum(g.DealerHand)
			ph := append([]int(nil), g.PlayerHand...)
			dh := append([]int(nil), g.DealerHand...)
			delete(activeGames, chatKey)
			gamesMu.Unlock()

			res := "🤝 *SERI!*"
			if ds > 21 || ps > ds {
				total := gameScores.Add(senderPhone, 35)
				res = fmt.Sprintf("🎉 *MENANG!* +35 poin (Total: %d)", total)
			} else if ds > ps {
				res = "😢 *DEALER MENANG!*"
			}
			replyQuote(evt, fmt.Sprintf("🃏 *HASIL BLACKJACK*\nKamu: %v (*%d*)\nDealer: %v (*%d*)\n\n%s", ph, ps, dh, ds, res))
			return true
		}
		gamesMu.Unlock()
		return false
	}

	gamesMu.Unlock()
	return false
}

func handleWerewolfCommand(evt *events.Message, args []string, senderPhone, chatKey string) bool {
	sub := "help"
	if len(args) > 0 {
		sub = strings.ToLower(args[0])
	}
	gamesMu.Lock()
	defer gamesMu.Unlock()

	switch sub {
	case "create", "buat", "start":
		if g, ok := activeGames[chatKey]; ok && g.Kind == "ww" && sub == "start" {
			if len(g.WWPlayers) < 3 {
				replyQuote(evt, "Minimal 3 pemain untuk memulai Werewolf (`/ww join`).")
				return true
			}
			roles := make([]string, len(g.WWPlayers))
			roles[0] = "Werewolf"
			roles[1] = "Seer"
			for i := 2; i < len(roles); i++ {
				roles[i] = "Villager"
			}
			rand.Shuffle(len(roles), func(i, j int) { roles[i], roles[j] = roles[j], roles[i] })
			g.WWRoles = map[string]string{}
			g.WWAlive = map[string]bool{}
			for i, p := range g.WWPlayers {
				g.WWRoles[p] = roles[i]
				g.WWAlive[p] = true
			}
			g.WWPhase = "day"
			replyQuote(evt, fmt.Sprintf("🐺 *WEREWOLF DIMULAI!* (%d pemain)\nDiskusikan dan vote dengan `/ww vote <nomor>` atau `/ww end`.", len(g.WWPlayers)))
			return true
		}
		activeGames[chatKey] = &activeGame{
			Kind:      "ww",
			StartedAt: time.Now(),
			Creator:   senderPhone,
			WWPlayers: []string{senderPhone},
			WWPhase:   "lobby",
		}
		replyQuote(evt, fmt.Sprintf("🐺 Lobby *Werewolf* dibuat oleh @%s!\nPemain lain ketik `/ww join`, lalu ketik `/ww start` (min 3 pemain).", senderPhone))
		return true

	case "join":
		g, ok := activeGames[chatKey]
		if !ok || g.Kind != "ww" || g.WWPhase != "lobby" {
			replyQuote(evt, "Belum ada lobby Werewolf. Ketik `/ww create`.")
			return true
		}
		if containsStr(g.WWPlayers, senderPhone) {
			replyQuote(evt, "Kamu sudah bergabung di lobby.")
			return true
		}
		g.WWPlayers = append(g.WWPlayers, senderPhone)
		replyQuote(evt, fmt.Sprintf("@%s bergabung! Total pemain: *%d*", senderPhone, len(g.WWPlayers)))
		return true

	case "vote":
		g, ok := activeGames[chatKey]
		if !ok || g.Kind != "ww" || g.WWPhase == "lobby" {
			replyQuote(evt, "Tidak ada game Werewolf yang sedang berjalan.")
			return true
		}
		if len(args) < 2 {
			replyQuote(evt, "Gunakan: `/ww vote <nomor>`")
			return true
		}
		target := extractTargetPhone(evt, args[1])
		if !g.WWAlive[target] {
			replyQuote(evt, "Target tidak valid atau sudah gugur.")
			return true
		}
		g.WWAlive[target] = false
		role := g.WWRoles[target]
		if role == "Werewolf" {
			delete(activeGames, chatKey)
			replyQuote(evt, fmt.Sprintf("☀️ @%s dieksekusi dan ternyata *WEREWOLF*! Warga desa menang!", target))
			return true
		}
		aliveCount := 0
		for _, alive := range g.WWAlive {
			if alive {
				aliveCount++
			}
		}
		if aliveCount <= 2 {
			delete(activeGames, chatKey)
			replyQuote(evt, fmt.Sprintf("💀 @%s (%s) dieksekusi. Werewolf menang!", target, role))
			return true
		}
		replyQuote(evt, fmt.Sprintf("☀️ @%s (%s) dieksekusi. Tersisa %d pemain hidup.", target, role, aliveCount))
		return true

	case "end", "stop":
		delete(activeGames, chatKey)
		replyQuote(evt, "🐺 Game Werewolf dihentikan.")
		return true

	default:
		replyQuote(evt, "🐺 *WEREWOLF*\n• `/ww create` — Buat lobby\n• `/ww join` — Gabung\n• `/ww start` — Mulai game\n• `/ww vote <nomor>` — Vote pemain\n• `/ww end` — Akhiri")
		return true
	}
}

func makeHint(ans string) string {
	runes := []rune(ans)
	var out strings.Builder
	for i, r := range runes {
		if r == ' ' || i == 0 || i == len(runes)-1 || i%3 == 0 {
			out.WriteRune(r)
		} else {
			out.WriteRune('_')
		}
	}
	return out.String()
}

func renderBombBoard(mines, opened map[int]bool, reveal bool) string {
	var sb strings.Builder
	sb.WriteString("💣 *BOMB GAME*\n")
	for i := 1; i <= 9; i++ {
		cell := fmt.Sprintf("%d️⃣", i)
		if opened[i] || (reveal && mines[i]) {
			if mines[i] {
				cell = "💥"
			} else {
				cell = "✅"
			}
		}
		sb.WriteString(cell)
		if i%3 == 0 {
			sb.WriteByte('\n')
		} else {
			sb.WriteByte(' ')
		}
	}
	return strings.TrimSpace(sb.String())
}

func renderMinesweeper(mines, opened map[int]bool, reveal bool) string {
	var sb strings.Builder
	sb.WriteString("🚩 *MINESWEEPER 5x5*\n")
	for i := 1; i <= 25; i++ {
		if opened[i] || (reveal && mines[i]) {
			if mines[i] {
				sb.WriteString("💣 ")
			} else {
				sb.WriteString("🟩 ")
			}
		} else {
			sb.WriteString(fmt.Sprintf("%02d ", i))
		}
		if i%5 == 0 {
			sb.WriteByte('\n')
		}
	}
	return strings.TrimSpace(sb.String())
}

func renderHangman(word string, guessed map[rune]bool, mistakes int) string {
	var display strings.Builder
	for _, r := range word {
		if guessed[r] {
			display.WriteRune(r)
		} else {
			display.WriteRune('_')
		}
		display.WriteByte(' ')
	}
	return fmt.Sprintf("🪢 *HANGMAN* (Salah: %d/6)\nKata: `%s`", mistakes, strings.TrimSpace(display.String()))
}

func suitOutcome(p, b string) string {
	if p == b {
		return "🤝 Seri!"
	}
	if (p == "batu" && b == "gunting") || (p == "gunting" && b == "kertas") || (p == "kertas" && b == "batu") {
		return "🎉 Kamu menang!"
	}
	return "😢 Kamu kalah!"
}

func bjSum(hand []int) int {
	total := 0
	aces := 0
	for _, c := range hand {
		total += c
		if c == 1 {
			aces++
		}
	}
	for aces > 0 && total+10 <= 21 {
		total += 10
		aces--
	}
	return total
}
