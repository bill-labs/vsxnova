pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Dialogs
import QtQuick.Layouts

ColumnLayout {
    id: panel
    required property var backend
    required property bool monitoring
    property var state: ({})
    property var draft: []
    property bool dirty: false
    property string requestError: ""

    function refresh(opening) {
        const next = backend.midiSoundFonts()
        if (opening || (state.Loading && !next.Loading && !next.StatusError && !next.Error)) {
            draft = next.Fonts || []
            dirty = false
            requestError = ""
            editor.currentIndex = Math.max(0, Math.min(editor.currentIndex, draft.length - 1))
        }
        state = next
    }

    onMonitoringChanged: {
        if (monitoring)
            refresh(true)
    }

    Timer {
        running: panel.monitoring && !!panel.state.Loading
        repeat: true
        interval: 100
        onTriggered: panel.refresh(false)
    }

    FileDialog {
        id: picker
        title: qsTranslate("MachineSettings", "Add SoundFont")
        nameFilters: [qsTranslate("MachineSettings", "SoundFont files (*.sf2 *.sf3 *.SF2 *.SF3)"),
                      qsTranslate("MachineSettings", "All files (*)")]
        onAccepted: editor.addFont(panel.backend.localPath(selectedFile))
    }

    SoundFontSettings {
        id: editor
        title: ""
        Layout.fillWidth: true
        enabled: !panel.state.Loading
        fonts: panel.draft
        maximum: panel.state.MaxSoundFonts || 0
        maximumOffset: panel.state.MaxBankOffset || 0
        saveFonts: list => {
            panel.draft = list
            panel.dirty = true
            panel.requestError = ""
            return true
        }
        onBrowseRequested: path => {
            picker.currentFolder = panel.backend.soundFontFolder(path)
            picker.open()
        }
    }

    ActionButton {
        objectName: "applySessionSoundFonts"
        Layout.alignment: Qt.AlignRight
        text: qsTr("Apply to running machine")
        enabled: panel.dirty && panel.draft.length > 0 && !panel.state.Loading
        onClicked: {
            const response = panel.backend.applyMIDISoundFonts(panel.draft)
            panel.requestError = response.Error || ""
            if (!response.Error)
                panel.state = response
        }
    }

    Label {
        Layout.fillWidth: true
        visible: text.length > 0
        wrapMode: Text.Wrap
        text: panel.state.Loading ? qsTr("Loading SoundFonts…")
                                  : panel.requestError || panel.state.StatusError || panel.state.Error ||
                                    (panel.dirty ? qsTr("Unapplied changes") : "")
    }
}
