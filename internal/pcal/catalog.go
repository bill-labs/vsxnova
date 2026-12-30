// SPDX-License-Identifier: GPL-3.0-or-later

package pcal

import (
	"embed"

	"go.one-one.info/calendar/i18n"
)

//go:embed locales/*.json locales/help.*.txt
var localesFS embed.FS

// messages is this program's own wording stacked on the engine's calendar
// vocabulary: a key the command line owns resolves from locales/ here, and
// month, weekday and holiday names fall through to the layer beneath. One
// value answers for both, so no caller has to know which layer a key is on.
var messages = mustCatalog()

func mustCatalog() *i18n.Catalog {
	c, err := i18n.New(localesFS, "locales", i18n.Builtin())
	if err != nil {
		panic("pcal: " + err.Error())
	}
	return c
}

func (profile Profile) name() string {
	if profile == ProfileDate {
		return "date"
	}
	return "cal"
}

// profileHelpText returns help in the selected language. The available
// language choices always depend on the machine's locale.
func profileHelpText(profile Profile, l, systemLanguage i18n.Locale) string {
	help := readHelp(profile.name(), l)
	if systemLanguage != i18n.EN {
		choices := "en|" + string(systemLanguage)
		help += "\n  --lang " + choices + ", --language " + choices + "\n      " +
			messages.T(l, "pcal.help.language", "system", string(systemLanguage)) + "\n"
	}
	return help + "\n" + readHelp("common", l)
}

func readHelp(name string, l i18n.Locale) string {
	filename := "locales/help." + name + "."
	data, err := localesFS.ReadFile(filename + string(l) + ".txt")
	if err != nil {
		data, err = localesFS.ReadFile(filename + string(i18n.Default) + ".txt")
		if err != nil {
			panic("pcal: " + err.Error())
		}
	}
	return string(data)
}
