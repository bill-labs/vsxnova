// SPDX-License-Identifier: GPL-3.0-or-later

package pcal

import (
	"fmt"
	"time"

	"go.one-one.info/calendar"
	"go.one-one.info/calendar/almanac"
	"go.one-one.info/calendar/astro"
	"go.one-one.info/calendar/civil"
	"go.one-one.info/calendar/names"
	"go.one-one.info/calendar/timescale"
)

type dayDetails uint8

const (
	dayAuto dayDetails = iota
	dayAstronomy
	dayZodiac
)

// Observer holds decimal degrees, positive north and east.
type Observer struct {
	Latitude, Longitude float64
}

func (o *Observer) valid() bool {
	return o != nil && o.Latitude >= -90 && o.Latitude <= 90 && o.Longitude >= -180 && o.Longitude <= 180
}

const unavailable = "N/A"

func (cfg config) astronomyColumns(desc almanac.Description, width int) (sun, moon []string, available bool) {
	date := desc.Date.RataDie().In(calendar.Gregorian)
	inRange := date.Era() == calendar.AnnoDomini && date.Year() >= astro.MinYear && date.Year() <= astro.MaxYear
	if cfg.details == dayAuto && !(inRange && cfg.observer.valid()) {
		return nil, nil, false
	}

	var solar astro.SunTimes
	var lunar astro.MoonTimes
	var lunarCalculated bool
	phase, dayLength, polar := unavailable, unavailable, ""
	if inRange {
		zone := cfg.dayZone
		start := localDayStart(date, zone)
		end := localDayStart(date.AddDays(1), zone)
		if start.Before(end) {
			// The phase describes the day at local noon.
			noon := time.Date(int(date.Year()), time.Month(date.Month()), int(date.Day()), 12, 0, 0, 0, zone)
			if ticks, err := timescale.FromTime(noon); err == nil {
				if info, err := astro.MoonPhaseAt(ticks); err == nil {
					phase = fmt.Sprintf("%s (%.0f%%)", names.MoonPhase(info.Phase.Key(), cfg.lang), 100*info.Illumination)
				}
			}
			if cfg.observer.valid() {
				first, firstErr := timescale.FromTime(start)
				last, lastErr := timescale.FromTime(end)
				if firstErr == nil && lastErr == nil {
					solar = solarForLocalDay(date, first, last, *cfg.observer)
					var err error
					lunar, err = astro.MoonTimesFor(first, last, cfg.observer.Latitude, cfg.observer.Longitude)
					lunarCalculated = err == nil
				}
			}
		}
	}
	solarCalculated := solar.SolarNoon != 0
	if cfg.details == dayAuto && !solarCalculated && phase == unavailable {
		return nil, nil, false
	}
	if solarCalculated {
		minutes := int(solar.DayLength.Round(time.Minute) / time.Minute)
		dayLength = messages.T(cfg.lang, "pcal.astro.duration", "hours", minutes/60, "minutes", minutes%60)
		switch solar.Status {
		case astro.SunAlwaysUp:
			polar = cfg.astroText("polarDay")
		case astro.SunAlwaysDown:
			polar = cfg.astroText("polarNight")
		}
	}

	sun = []string{"", cfg.astroText("sun"), "",
		cfg.astroCrossing("rise", solar.Sunrise, solarCalculated),
		cfg.astroCrossing("set", solar.Sunset, solarCalculated),
		cfg.astroText("noon") + ":", astroTime(solar.SolarNoon, cfg.dayZone),
		cfg.astroText("dayLength") + ":", dayLength}
	if polar != "" {
		sun = append(sun, polar)
	}
	if len(desc.Holidays) != 0 {
		sun = append(sun, "")
		for _, holiday := range desc.Holidays {
			sun = append(sun, wrapToWidth(holidayName(cfg, holiday), width-2)...)
		}
	}
	moon = []string{"", cfg.astroText("moon"), "",
		cfg.astroCrossing("rise", lunar.Rise, lunarCalculated),
		cfg.astroCrossing("set", lunar.Set, lunarCalculated),
		cfg.astroFact("phase", phase)}
	return sun, moon, true
}

func (cfg config) astroText(key string) string {
	return messages.T(cfg.lang, "pcal.astro."+key)
}

func (cfg config) astroFact(key, value string) string {
	return cfg.astroText(key) + ": " + value
}

func (cfg config) astroCrossing(key string, ticks timescale.Ticks, calculated bool) string {
	if calculated && ticks == 0 {
		return cfg.astroFact(key, cfg.astroText("noEvent"))
	}
	return cfg.astroFact(key, astroTime(ticks, cfg.dayZone))
}

func astroTime(ticks timescale.Ticks, zone *time.Location) string {
	if ticks == 0 {
		return unavailable
	}
	instant, err := civil.InLocation(ticks, zone)
	if err != nil {
		return unavailable
	}
	return instant.Format("%H:%M")
}

func localDayStart(date calendar.Date, zone *time.Location) time.Time {
	year, month, day := int(date.Year()), time.Month(date.Month()), int(date.Day())
	midnight := time.Date(year, month, day, 0, 0, 0, 0, zone)
	// A transition at midnight can make time.Date choose the previous
	// evening. The next zone boundary is the start of the requested day.
	actualYear, actualMonth, actualDay := midnight.Date()
	actualDate := time.Date(actualYear, actualMonth, actualDay, 0, 0, 0, 0, time.UTC)
	if actualDate.Before(time.Date(year, month, day, 0, 0, 0, 0, time.UTC)) {
		if _, next := midnight.ZoneBounds(); !next.IsZero() {
			return next
		}
	}
	return midnight
}

func solarForLocalDay(date calendar.Date, first, last timescale.Ticks, observer Observer) astro.SunTimes {
	var result astro.SunTimes
	// A time zone can lie across the date line from the observer's solar
	// time. Select the events that actually land in the requested local day.
	for offset := int64(-2); offset <= 2; offset++ {
		events, err := astro.SunTimesFor(date.AddDays(offset), observer.Latitude, observer.Longitude)
		if err != nil {
			continue
		}
		if events.SolarNoon >= first && events.SolarNoon < last {
			result.SolarNoon, result.DayLength, result.Status = events.SolarNoon, events.DayLength, events.Status
		}
		if events.Sunrise >= first && events.Sunrise < last {
			result.Sunrise = events.Sunrise
		}
		if events.Sunset >= first && events.Sunset < last {
			result.Sunset = events.Sunset
		}
	}
	return result
}
