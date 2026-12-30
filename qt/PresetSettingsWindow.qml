pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

SettingsWindow {
    id: picker
    objectName: "machinePresetBrowser"
    required property var backend
    required property bool showSoundFonts
    property bool browsing: false
    property bool requested: false
    property string actionError: ""
    property var preview: ({})

    width: 750
    height: 560
    minimumWidth: 520
    minimumHeight: 420
    title: qsTranslate("SessionWindow", "Presets")

    onOpening: {
        backend.startDraftMIDIPresets()
        browser.resetFilters()
        browsing = true
    }
    onVisibleChanged: {
        if (visible || !browsing)
            return
        browsing = false
        keyboard.releaseAll()
        backend.stopDraftMIDIPresets()
        browser.resetFilters()
        requested = false
        preview = ({})
        actionError = ""
    }

    function play(note, velocity) {
        if (!browser.selected || browser.selected.outOfRange)
            return false
        if (velocity && !requested) {
            const preset = browser.selected
            actionError = backend.selectMIDIPreview(preset.font, preset.bank, preset.program)
            if (actionError)
                return false
            requested = true
            preview = backend.midiPreviewStatus()
        }
        if (backend.midiPreviewNote(note, velocity))
            return true
        if (velocity) {
            actionError = backend.midiPreviewStatus().Error || qsTranslate("SynthesizerWindow", "Could not play the preview.")
            requested = false
        }
        return false
    }

    Timer {
        interval: 100
        repeat: true
        running: picker.browsing && !!picker.preview.Loading
        onTriggered: {
            picker.preview = picker.backend.midiPreviewStatus()
            if (picker.preview.Error)
                picker.requested = false
        }
    }

    body: ColumnLayout {
        spacing: 10

        MidiPresetBrowser {
            id: browser
            Layout.fillWidth: true
            Layout.fillHeight: true
            backend: picker.backend
            monitoring: picker.browsing
            showSoundFonts: picker.showSoundFonts
            compact: picker.width < 675
            revision: 0
            onPresetChanged: {
                keyboard.releaseAll()
                picker.backend.stopMIDIPreview()
                picker.requested = false
                picker.actionError = ""
                picker.preview = ({})
            }
        }

        SettingsFrame {
            visible: !!browser.selected
            Label {
                Layout.fillWidth: true
                Layout.minimumWidth: 0
                text: [browser.selected?.name || qsTranslate("MidiPresetBrowser", "Unnamed preset"),
                       browser.selectedSource].filter(Boolean).join(" · ")
                textFormat: Text.PlainText
                elide: Text.ElideRight
                font.weight: Font.DemiBold
            }
            MidiKeyboard {
                id: keyboard
                Layout.fillWidth: true
                Layout.minimumWidth: 0
                enabled: !!browser.selected && !browser.selected.outOfRange
                accent: picker.palette.highlight
                sendNote: (note, velocity) => picker.play(note, velocity)
                releaseNotes: () => picker.backend.releaseMIDIPreview()
                physicalStep: scan => picker.backend.midiPianoKey(scan)
            }
            Label {
                Layout.fillWidth: true
                Layout.minimumWidth: 0
                wrapMode: Text.Wrap
                textFormat: Text.PlainText
                text: picker.actionError || picker.preview.Error
                      || (picker.preview.Loading ? qsTranslate("SynthesizerWindow", "Loading instrument…")
                          : browser.selected?.outOfRange ? qsTranslate("MidiPresetBrowser", "Outside MIDI range")
                          : qsTranslate("SynthesizerWindow", "Click the piano to play with the computer keyboard."))
            }
        }
    }
}
