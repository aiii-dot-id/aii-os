package app

import (
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func (a *App) speechMonth(now time.Time) string {
	return now.In(a.speechZone()).Format("2006-01")
}

func speechZoneFor(name string) *time.Location {
	name = strings.TrimSpace(name)
	if name == "" {
		return time.UTC
	}
	loc, err := timeLoadLocation(name)
	if err != nil || loc == nil {
		return time.UTC
	}
	return loc
}

func (a *App) speechZone() *time.Location {
	return speechZoneFor(a.configSnapshot().Timezone)
}

func (a *App) speechResets(now time.Time) time.Time {
	in := now.In(a.speechZone())
	return time.Date(in.Year(), in.Month(), 1, 0, 0, 0, 0, in.Location()).AddDate(0, 1, 0)
}

func (a *App) speechPeriod(now time.Time) (month string, resets time.Time) {
	in := now.In(a.speechZone())
	return in.Format("2006-01"), time.Date(in.Year(), in.Month(), 1, 0, 0, 0, 0, in.Location()).AddDate(0, 1, 0)
}

func (a *App) meterSpeech(provider, direction string, characters int, heard time.Duration) {
	if a.store == nil || strings.TrimSpace(provider) == "" {
		return
	}
	period := a.speechMonth(voiceNow())

	a.speechReserveMu.Lock()
	defer a.speechReserveMu.Unlock()
	a.meterSpeechHeld(provider, direction, period, characters, heard)
}

func (a *App) meterAndSettleHearing(provider string, heard time.Duration) {
	period := a.speechMonth(voiceNow())
	a.speechReserveMu.Lock()
	defer a.speechReserveMu.Unlock()
	if a.store != nil && strings.TrimSpace(provider) != "" {
		a.meterSpeechHeld(provider, "stt", period, 0, heard)
	}
	if heard > 0 {
		a.speechReservedHeard -= heard
		if a.speechReservedHeard < 0 {
			a.speechReservedHeard = 0
		}
	}
}

func (a *App) meterSpeechHeld(provider, direction, period string, characters int, heard time.Duration) {
	ms := heard.Milliseconds()
	if ms < 0 {
		ms = 0
	}
	use := store.SpeechUse{
		Provider: provider, Direction: direction, Period: period,
		Requests: 1, Characters: characters, Ms: ms,
	}

	owed := a.speechOwed[:0:0]
	joined := false
	for _, o := range a.speechOwed {
		if o.Provider == use.Provider && o.Direction == use.Direction && o.Period == use.Period {
			o.Requests += use.Requests
			o.Characters += use.Characters
			o.Ms += use.Ms
			joined = true
		}
		owed = append(owed, o)
	}
	if !joined {
		owed = append(owed, use)
	}
	a.speechOwed = nil
	for _, u := range owed {
		err := a.store.AddSpeechUse(u)
		if err == nil {
			continue
		}
		a.speechOwed = append(a.speechOwed, u)
		if u.Provider == use.Provider && u.Direction == use.Direction && u.Period == use.Period {

			logsink.Warn("voice.error", "the speech meter could not record %s (%s, %s): %d characters, %d ms; it is held as owed (%d requests owed in all) until a write succeeds: %v",
				use.Provider, use.Direction, use.Period, use.Characters, use.Ms, u.Requests, err)
		}
	}
}

var errSpeechMeter = errors.New("the speech meter cannot be read")

var errSpeechCeiling = errors.New("speech ceiling reached")

type speechReserveError struct {
	msg       string
	cause     error
	exhausted bool
	period    string
	resets    time.Time
}

func (e *speechReserveError) Error() string { return e.msg }
func (e *speechReserveError) Unwrap() error { return e.cause }

func (a *App) speechSpent(direction string) (characters int, heard time.Duration, err error) {
	a.speechReserveMu.Lock()
	defer a.speechReserveMu.Unlock()
	return a.speechSpentHeld(direction)
}

func (a *App) speechSpentHeld(direction string) (characters int, heard time.Duration, err error) {
	return a.speechSpentHeldForPeriod(direction, a.speechMonth(voiceNow()))
}

func (a *App) speechSpentHeldForPeriod(direction, month string) (characters int, heard time.Duration, err error) {
	if a.store == nil {
		return 0, 0, errSpeechMeter
	}
	used, err := a.store.SpeechUsed(month)
	if err != nil {
		return 0, 0, fmt.Errorf("%w: %v", errSpeechMeter, err)
	}
	for _, u := range append(used, a.speechOwed...) {
		if u.Direction != direction || u.Period != month {
			continue
		}
		characters += u.Characters
		heard += time.Duration(u.Ms) * time.Millisecond
	}
	return characters, heard, nil
}

func (a *App) reserveSpeaking(characters int) error {
	a.speechReserveMu.Lock()
	defer a.speechReserveMu.Unlock()
	if limit := a.configSnapshot().Speech.TTS.MonthlyCharacters; limit > 0 {
		month, resets := a.speechPeriod(voiceNow())
		spent, _, err := a.speechSpentHeldForPeriod("tts", month)
		if err != nil {
			logsink.Warn("voice.error", "a spoken reply was refused: %v", err)
			return fmt.Errorf("this month's spending on spoken replies cannot be read, so its ceiling (%d characters) cannot be checked — nothing is sent to the service until it can", limit)
		}
		if spent+a.speechReservedChars+characters > limit {
			way := ""
			if a.speechReservedChars > 0 {
				way = fmt.Sprintf(" and %d on their way", a.speechReservedChars)
			}
			return fmt.Errorf("this month's ceiling for spoken replies (%d characters) is reached — %d spent%s, and it lifts on %s",
				limit, spent, way, resets.Format("2 January"))
		}
	}
	a.speechReservedChars += characters
	return nil
}

func (a *App) settleSpeaking(characters int) {
	if characters <= 0 {
		return
	}
	a.speechReserveMu.Lock()
	a.speechReservedChars -= characters
	if a.speechReservedChars < 0 {
		a.speechReservedChars = 0
	}
	a.speechReserveMu.Unlock()
}

func (a *App) reserveHearing(d time.Duration) error {
	return a.reserveHearingFor(a.configSnapshot().Speech.STT.MonthlyMinutes, d)
}

func (a *App) reserveHearingFor(limit int, d time.Duration) error {
	a.speechReserveMu.Lock()
	defer a.speechReserveMu.Unlock()
	if limit > 0 {
		month, resets := a.speechPeriod(voiceNow())
		_, spent, err := a.speechSpentHeldForPeriod("stt", month)
		if err != nil {
			logsink.Warn("voice.error", "listening was refused: %v", err)
			return &speechReserveError{
				msg:   fmt.Sprintf("this month's listening cannot be read, so the microphone's ceiling (%d minutes) cannot be checked — nothing is sent to the service until it can", limit),
				cause: err,
			}
		}
		capDur := time.Duration(limit) * time.Minute
		if spent+a.speechReservedHeard+d > capDur {
			way := ""
			if a.speechReservedHeard > 0 {
				way = fmt.Sprintf(" and %s on its way", a.speechReservedHeard.Round(time.Second))
			}
			return &speechReserveError{
				msg: fmt.Sprintf("this month's ceiling for the microphone (%d minutes) is reached — %s spent%s, and it lifts on %s",
					limit, spent.Round(time.Second), way, resets.Format("2 January")),
				cause:     errSpeechCeiling,
				exhausted: spent >= capDur,
				period:    month,
				resets:    resets,
			}
		}
	}
	a.speechReservedHeard += d
	return nil
}

func (a *App) settleHearing(d time.Duration) {
	if d <= 0 {
		return
	}
	a.speechReserveMu.Lock()
	a.speechReservedHeard -= d
	if a.speechReservedHeard < 0 {
		a.speechReservedHeard = 0
	}
	a.speechReserveMu.Unlock()
}

func (a *App) speechSpend() (spent []dashboard.SpeechSpent, unreadable bool) {
	if a.store == nil {

		return nil, true
	}
	month := a.speechMonth(voiceNow())

	a.speechReserveMu.Lock()
	defer a.speechReserveMu.Unlock()
	used, err := a.store.SpeechUsed(month)
	if err != nil {
		used, unreadable = nil, true
	}
	if speechSpendBetweenReads != nil {
		speechSpendBetweenReads()
	}
	for _, o := range a.speechOwed {
		if o.Period != month {
			continue
		}
		merged := false
		for i := range used {
			if used[i].Provider == o.Provider && used[i].Direction == o.Direction {
				used[i].Requests += o.Requests
				used[i].Characters += o.Characters
				used[i].Ms += o.Ms
				merged = true
			}
		}
		if !merged {
			used = append(used, o)
		}
	}
	out := make([]dashboard.SpeechSpent, 0, len(used))
	for _, u := range used {
		out = append(out, dashboard.SpeechSpent{
			Provider: u.Provider, Direction: u.Direction, Requests: u.Requests,
			Characters: u.Characters, Seconds: int((time.Duration(u.Ms) * time.Millisecond).Round(time.Second) / time.Second),
		})
	}
	return out, unreadable
}

var speechSpendBetweenReads func()
