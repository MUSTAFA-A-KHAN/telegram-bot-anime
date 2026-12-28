package modbot

import (
	"sort"
	"testing"
	"unicode/utf16"

	"github.com/robfig/cron/v3"
)

// Telegram measures length in UTF-16 code units; counting the raw HTML is a
// conservative upper bound since tags are stripped before the check.
func telegramLen(s string) int {
	return len(utf16.Encode([]rune(s)))
}

func TestAthkarMessagesFitTelegramLimit(t *testing.T) {
	for _, morning := range []bool{true, false} {
		if n := telegramLen(athkarMessage(morning)); n > 4096 {
			t.Errorf("athkar message (morning=%v) is %d units, Telegram limit is 4096", morning, n)
		}
	}
}

func TestKahfCaptionFitsTelegramLimit(t *testing.T) {
	if n := telegramLen(kahfReminderText); n > 1024 {
		t.Errorf("Al-Kahf caption is %d units, Telegram caption limit is 1024", n)
	}
}

func TestReminderSchedulesParse(t *testing.T) {
	for _, spec := range []string{kahfSchedule, morningAthkarSchedule, eveningAthkarSchedule} {
		if _, err := cron.ParseStandard(spec); err != nil {
			t.Errorf("invalid schedule %q: %v", spec, err)
		}
	}
}

func TestReminderTargetsOnlyIncludeEnabledChats(t *testing.T) {
	settingsCache = map[int64]*ModChatSettings{
		-100: {ChatID: -100, KahfReminder: true, KahfThreadID: 7},
		-200: {ChatID: -200, DailyAthkar: true, AthkarThreadID: 9},
		-300: {ChatID: -300, KahfReminder: true, DailyAthkar: true},
		-400: {ChatID: -400},
	}

	kahf := kahfTargets()
	sort.Slice(kahf, func(i, j int) bool { return kahf[i].ChatID > kahf[j].ChatID })
	wantKahf := []reminderTarget{{ChatID: -100, ThreadID: 7}, {ChatID: -300}}
	if len(kahf) != len(wantKahf) || kahf[0] != wantKahf[0] || kahf[1] != wantKahf[1] {
		t.Errorf("kahfTargets() = %v, want %v", kahf, wantKahf)
	}

	athkar := athkarTargets()
	sort.Slice(athkar, func(i, j int) bool { return athkar[i].ChatID > athkar[j].ChatID })
	wantAthkar := []reminderTarget{{ChatID: -200, ThreadID: 9}, {ChatID: -300}}
	if len(athkar) != len(wantAthkar) || athkar[0] != wantAthkar[0] || athkar[1] != wantAthkar[1] {
		t.Errorf("athkarTargets() = %v, want %v", athkar, wantAthkar)
	}
}

func TestGetChatSettingsCopiesReminderFields(t *testing.T) {
	settingsCache = map[int64]*ModChatSettings{
		-1: {ChatID: -1, KahfReminder: true, KahfThreadID: 3, DailyAthkar: true, AthkarThreadID: 4},
	}

	got := GetChatSettings(-1)
	if !got.KahfReminder || got.KahfThreadID != 3 || !got.DailyAthkar || got.AthkarThreadID != 4 {
		t.Errorf("GetChatSettings dropped reminder fields: %+v", got)
	}
}

func TestSettingsKeyboardHasReminderToggles(t *testing.T) {
	kb := getSettingsKeyboard(&ModChatSettings{KahfReminder: true})

	found := map[string]string{}
	for _, row := range kb.InlineKeyboard {
		for _, btn := range row {
			if btn.CallbackData != nil {
				found[*btn.CallbackData] = btn.Text
			}
		}
	}
	if found["toggle_kahf_reminder"] != "🟢 Friday Surah Al-Kahf: ON" {
		t.Errorf("unexpected Al-Kahf toggle label %q", found["toggle_kahf_reminder"])
	}
	if found["toggle_daily_athkar"] != "🔴 Daily Athkar: OFF" {
		t.Errorf("unexpected athkar toggle label %q", found["toggle_daily_athkar"])
	}
}
