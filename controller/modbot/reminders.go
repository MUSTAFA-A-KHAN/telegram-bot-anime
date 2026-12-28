package modbot

import (
	"errors"
	"fmt"
	"io/ioutil"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // embed zone data so LoadLocation works on Windows and minimal Linux hosts

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api"
	"github.com/robfig/cron/v3"
)

// Islamic reminders are opt-in per chat from /modsettings. All schedules are
// evaluated in the timezone from MODBOT_TIMEZONE (default Asia/Riyadh).
const (
	defaultReminderTimezone = "Asia/Riyadh"

	kahfSchedule          = "0 8 * * 5"  // Friday 08:00
	morningAthkarSchedule = "0 6 * * *"  // daily 06:00
	eveningAthkarSchedule = "0 17 * * *" // daily 17:00

	// Mishary Rashid Alafasy recitation (~32 MB). Telegram refuses to fetch
	// audio URLs over 20 MB itself, so the bot downloads and uploads it once,
	// then reuses the returned file_id for every other chat.
	kahfAudioURL        = "https://download.quranicaudio.com/quran/mishaari_raashid_al_3afaasee/018.mp3"
	kahfReadURL         = "https://quran.com/18"
	fullAthkarURL       = "https://www.hisnmuslim.com/i/ar/27"
	kahfDownloadRetry   = 15 * time.Minute
	kahfDownloadTimeout = 3 * time.Minute
)

const kahfReminderText = "🕌 <b>جمعة مباركة</b>\n\n" +
	"📖 تذكير بقراءة <b>سورة الكهف</b>\n\n" +
	"قال رسول الله ﷺ: «من قرأ سورة الكهف في يوم الجمعة أضاء له من النور ما بين الجمعتين»\n" +
	"<i>(رواه الحاكم والبيهقي، وصححه الألباني)</i>\n\n" +
	"🤲 وأكثروا من الصلاة على النبي ﷺ في هذا اليوم المبارك"

type dhikr struct {
	Text  string
	Count string
}

var morningAthkar = []dhikr{
	{"أعوذ بالله من الشيطان الرجيم\n﴿الله لا إله إلا هو الحي القيوم ۚ لا تأخذه سنة ولا نوم ۚ له ما في السماوات وما في الأرض ۗ من ذا الذي يشفع عنده إلا بإذنه ۚ يعلم ما بين أيديهم وما خلفهم ۖ ولا يحيطون بشيء من علمه إلا بما شاء ۚ وسع كرسيه السماوات والأرض ۖ ولا يئوده حفظهما ۚ وهو العلي العظيم﴾", "مرة واحدة"},
	{"قراءة سورة ﴿قل هو الله أحد﴾ و﴿قل أعوذ برب الفلق﴾ و﴿قل أعوذ برب الناس﴾", "3 مرات"},
	{"أصبحنا وأصبح الملك لله، والحمد لله، لا إله إلا الله وحده لا شريك له، له الملك وله الحمد وهو على كل شيء قدير، رب أسألك خير ما في هذا اليوم وخير ما بعده، وأعوذ بك من شر ما في هذا اليوم وشر ما بعده، رب أعوذ بك من الكسل وسوء الكبر، رب أعوذ بك من عذاب في النار وعذاب في القبر", "مرة واحدة"},
	{"اللهم بك أصبحنا، وبك أمسينا، وبك نحيا، وبك نموت، وإليك النشور", "مرة واحدة"},
	{"اللهم أنت ربي لا إله إلا أنت، خلقتني وأنا عبدك، وأنا على عهدك ووعدك ما استطعت، أعوذ بك من شر ما صنعت، أبوء لك بنعمتك علي، وأبوء لك بذنبي فاغفر لي، فإنه لا يغفر الذنوب إلا أنت", "مرة واحدة"},
	{"أصبحنا على فطرة الإسلام، وعلى كلمة الإخلاص، وعلى دين نبينا محمد ﷺ، وعلى ملة أبينا إبراهيم حنيفا مسلما وما كان من المشركين", "مرة واحدة"},
	{"بسم الله الذي لا يضر مع اسمه شيء في الأرض ولا في السماء وهو السميع العليم", "3 مرات"},
	{"رضيت بالله ربا، وبالإسلام دينا، وبمحمد ﷺ نبيا", "3 مرات"},
	{"حسبي الله لا إله إلا هو عليه توكلت وهو رب العرش العظيم", "7 مرات"},
	{"يا حي يا قيوم برحمتك أستغيث، أصلح لي شأني كله، ولا تكلني إلى نفسي طرفة عين", "مرة واحدة"},
	{"سبحان الله وبحمده عدد خلقه، ورضا نفسه، وزنة عرشه، ومداد كلماته", "3 مرات"},
	{"لا إله إلا الله وحده لا شريك له، له الملك وله الحمد وهو على كل شيء قدير", "10 مرات"},
	{"سبحان الله وبحمده", "100 مرة"},
	{"أستغفر الله وأتوب إليه", "100 مرة"},
	{"اللهم صل وسلم على نبينا محمد", "10 مرات"},
}

var eveningAthkar = []dhikr{
	{"أعوذ بالله من الشيطان الرجيم\n﴿الله لا إله إلا هو الحي القيوم ۚ لا تأخذه سنة ولا نوم ۚ له ما في السماوات وما في الأرض ۗ من ذا الذي يشفع عنده إلا بإذنه ۚ يعلم ما بين أيديهم وما خلفهم ۖ ولا يحيطون بشيء من علمه إلا بما شاء ۚ وسع كرسيه السماوات والأرض ۖ ولا يئوده حفظهما ۚ وهو العلي العظيم﴾", "مرة واحدة"},
	{"قراءة سورة ﴿قل هو الله أحد﴾ و﴿قل أعوذ برب الفلق﴾ و﴿قل أعوذ برب الناس﴾", "3 مرات"},
	{"أمسينا وأمسى الملك لله، والحمد لله، لا إله إلا الله وحده لا شريك له، له الملك وله الحمد وهو على كل شيء قدير، رب أسألك خير ما في هذه الليلة وخير ما بعدها، وأعوذ بك من شر ما في هذه الليلة وشر ما بعدها، رب أعوذ بك من الكسل وسوء الكبر، رب أعوذ بك من عذاب في النار وعذاب في القبر", "مرة واحدة"},
	{"اللهم بك أمسينا، وبك أصبحنا، وبك نحيا، وبك نموت، وإليك المصير", "مرة واحدة"},
	{"اللهم أنت ربي لا إله إلا أنت، خلقتني وأنا عبدك، وأنا على عهدك ووعدك ما استطعت، أعوذ بك من شر ما صنعت، أبوء لك بنعمتك علي، وأبوء لك بذنبي فاغفر لي، فإنه لا يغفر الذنوب إلا أنت", "مرة واحدة"},
	{"أمسينا على فطرة الإسلام، وعلى كلمة الإخلاص، وعلى دين نبينا محمد ﷺ، وعلى ملة أبينا إبراهيم حنيفا مسلما وما كان من المشركين", "مرة واحدة"},
	{"بسم الله الذي لا يضر مع اسمه شيء في الأرض ولا في السماء وهو السميع العليم", "3 مرات"},
	{"رضيت بالله ربا، وبالإسلام دينا، وبمحمد ﷺ نبيا", "3 مرات"},
	{"حسبي الله لا إله إلا هو عليه توكلت وهو رب العرش العظيم", "7 مرات"},
	{"يا حي يا قيوم برحمتك أستغيث، أصلح لي شأني كله، ولا تكلني إلى نفسي طرفة عين", "مرة واحدة"},
	{"أعوذ بكلمات الله التامات من شر ما خلق", "3 مرات"},
	{"لا إله إلا الله وحده لا شريك له، له الملك وله الحمد وهو على كل شيء قدير", "10 مرات"},
	{"سبحان الله وبحمده", "100 مرة"},
	{"اللهم صل وسلم على نبينا محمد", "10 مرات"},
}

var (
	kahfAudioMu          sync.Mutex
	kahfAudioFileID      string    // file_id of the uploaded recitation, reused after the first upload
	kahfDownloadFailedAt time.Time // avoids re-downloading for every chat while the CDN is failing
)

type reminderTarget struct {
	ChatID   int64
	ThreadID int
}

// startIslamicReminders registers the Friday Al-Kahf and daily athkar jobs.
func startIslamicReminders(bot *tgbotapi.BotAPI) {
	loc := reminderLocation()
	c := cron.New(cron.WithLocation(loc))

	jobs := []struct {
		spec string
		fn   func()
	}{
		{kahfSchedule, func() {
			broadcastReminder("Surah Al-Kahf", kahfTargets(), func(t reminderTarget) error {
				return sendKahfReminder(bot, t.ChatID, t.ThreadID)
			})
		}},
		{morningAthkarSchedule, func() {
			broadcastReminder("morning athkar", athkarTargets(), func(t reminderTarget) error {
				return sendAthkar(bot, t.ChatID, t.ThreadID, true)
			})
		}},
		{eveningAthkarSchedule, func() {
			broadcastReminder("evening athkar", athkarTargets(), func(t reminderTarget) error {
				return sendAthkar(bot, t.ChatID, t.ThreadID, false)
			})
		}},
	}
	for _, j := range jobs {
		if _, err := c.AddFunc(j.spec, j.fn); err != nil {
			log.Printf("ModBot: failed to schedule reminder %q: %v", j.spec, err)
		}
	}

	c.Start()
	log.Printf("ModBot Islamic reminders scheduled in timezone %s", loc)
}

func reminderLocation() *time.Location {
	name := strings.TrimSpace(os.Getenv("MODBOT_TIMEZONE"))
	if name == "" {
		name = defaultReminderTimezone
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		log.Printf("ModBot: invalid MODBOT_TIMEZONE %q (%v), using %s", name, err, defaultReminderTimezone)
		loc, _ = time.LoadLocation(defaultReminderTimezone)
	}
	return loc
}

func kahfTargets() []reminderTarget {
	return reminderTargets(func(s *ModChatSettings) (bool, int) { return s.KahfReminder, s.KahfThreadID })
}

func athkarTargets() []reminderTarget {
	return reminderTargets(func(s *ModChatSettings) (bool, int) { return s.DailyAthkar, s.AthkarThreadID })
}

func reminderTargets(pick func(*ModChatSettings) (enabled bool, threadID int)) []reminderTarget {
	settingsMutex.RLock()
	defer settingsMutex.RUnlock()

	targets := make([]reminderTarget, 0)
	for chatID, s := range settingsCache {
		if enabled, threadID := pick(s); enabled {
			targets = append(targets, reminderTarget{ChatID: chatID, ThreadID: threadID})
		}
	}
	return targets
}

// broadcastReminder sends to each chat sequentially so the Al-Kahf upload
// happens once and the global Telegram rate limit is respected.
func broadcastReminder(name string, targets []reminderTarget, send func(reminderTarget) error) {
	sent := 0
	for _, t := range targets {
		if err := send(t); err != nil {
			log.Printf("ModBot: failed to send %s to chat %d: %v", name, t.ChatID, err)
		} else {
			sent++
		}
		time.Sleep(100 * time.Millisecond)
	}
	log.Printf("ModBot: sent %s to %d/%d chats", name, sent, len(targets))
}

// sendKahfReminder posts the Friday reminder with the Al-Kahf recitation
// attached, falling back to a text reminder if the audio cannot be sent.
func sendKahfReminder(bot *tgbotapi.BotAPI, chatID int64, threadID int) error {
	err := sendKahfAudio(bot, chatID, threadID)
	if err == nil {
		return nil
	}
	log.Printf("ModBot: Al-Kahf audio failed for chat %d, sending text reminder: %v", chatID, err)

	msg := tgbotapi.NewMessage(chatID, kahfReminderText)
	msg.ParseMode = "HTML"
	msg.MessageThreadID = threadID
	msg.DisableWebPagePreview = true
	msg.ReplyMarkup = kahfKeyboard()
	_, err = bot.Send(msg)
	return err
}

func sendKahfAudio(bot *tgbotapi.BotAPI, chatID int64, threadID int) error {
	// Held across the upload so concurrent callers wait and reuse the file_id.
	kahfAudioMu.Lock()
	defer kahfAudioMu.Unlock()

	var audio tgbotapi.AudioConfig
	if kahfAudioFileID != "" {
		audio = tgbotapi.NewAudioShare(chatID, kahfAudioFileID)
	} else {
		if time.Since(kahfDownloadFailedAt) < kahfDownloadRetry {
			return errors.New("recitation download failed recently")
		}
		data, err := downloadKahfAudio()
		if err != nil {
			kahfDownloadFailedAt = time.Now()
			return err
		}
		audio = tgbotapi.NewAudioUpload(chatID, tgbotapi.FileBytes{Name: "Surah-Al-Kahf.mp3", Bytes: data})
	}
	audio.MessageThreadID = threadID
	audio.Title = "سورة الكهف"
	audio.Performer = "مشاري راشد العفاسي"
	audio.Caption = kahfReminderText
	audio.ParseMode = "HTML"
	audio.ReplyMarkup = kahfKeyboard()

	sent, err := bot.Send(audio)
	if err != nil {
		return err
	}
	if sent.Audio != nil {
		kahfAudioFileID = sent.Audio.FileID
	}
	return nil
}

func downloadKahfAudio() ([]byte, error) {
	client := &http.Client{Timeout: kahfDownloadTimeout}
	resp, err := client.Get(kahfAudioURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download recitation: unexpected status %s", resp.Status)
	}
	return ioutil.ReadAll(resp.Body)
}

func kahfKeyboard() tgbotapi.InlineKeyboardMarkup {
	return tgbotapi.NewInlineKeyboardMarkup(
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonURL("📖 اقرأ سورة الكهف", kahfReadURL),
		),
	)
}

func sendAthkar(bot *tgbotapi.BotAPI, chatID int64, threadID int, morning bool) error {
	msg := tgbotapi.NewMessage(chatID, athkarMessage(morning))
	msg.ParseMode = "HTML"
	msg.MessageThreadID = threadID
	msg.DisableWebPagePreview = true
	msg.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonURL("📿 الأذكار كاملة", fullAthkarURL),
		),
	)
	_, err := bot.Send(msg)
	return err
}

func athkarMessage(morning bool) string {
	title, list := "🌅 <b>أذكار الصباح</b>", morningAthkar
	if !morning {
		title, list = "🌇 <b>أذكار المساء</b>", eveningAthkar
	}

	var b strings.Builder
	b.WriteString(title)
	b.WriteString("\n\n")
	for _, d := range list {
		fmt.Fprintf(&b, "▪️ %s\n<i>(%s)</i>\n\n", d.Text, d.Count)
	}
	return strings.TrimSpace(b.String())
}

// isMorningNow decides which athkar /athkar sends when no argument is given.
func isMorningNow() bool {
	return time.Now().In(reminderLocation()).Hour() < 12
}
