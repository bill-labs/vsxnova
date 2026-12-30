pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import "ControlColors.js" as ControlColors
import VSXNova

ApplicationWindow {
    id: midiPanel
    required property Machine backend
    objectName: "midiPanel"
    transientParent: null
    visible: false
    width: hasPresets ? 800 : 540
    height: hasPresets ? 650 : 265
    minimumWidth: 430
    minimumHeight: hasPresets ? (keyboardExpanded ? (width < 510 ? 560 : 460) : 350) : 205
    font.pixelSize: 14
    readonly property int presetsPage: 0
    readonly property int settingsPage: 1
    readonly property int channelsPage: 2
    property int currentPage: presetsPage
    readonly property bool hasPresets: !!midiPanel.backend.midiMix.available
    readonly property bool fluidSynth: !!midiPanel.backend.midiMix.fluidSynth
    readonly property bool currentPresets: currentPage === presetsPage
    readonly property bool canPlay: guestMode ? midiPanel.active && !midiPanel.backend.paused
                                              : midiPanel.active && !!midiPresets.selected
    property bool guestMode: !hasPresets
    property bool keyboardExpanded: true
    property int midiChannel: 0
    property var preview: ({})
    property string requestedPreview: ""
    readonly property string selectedPreview: midiPresets.selected
                                              ? midiPresets.revision + ":" + midiPresets.identify(midiPresets.selected) : ""
    readonly property var selectedPreviewStatus: requestedPreview === selectedPreview ? preview : ({})
    property string actionError: ""
    readonly property string engineName: backend.midiMix.munt ? "Munt" : fluidSynth ? "FluidSynth" : qsTr("MIDI keyboard")
    title: backend.title ? engineName + " — " + backend.title : engineName

    function open() {
        show()
        raise()
        requestActivate()
    }

    onVisibleChanged: {
        if (visible) {
            actionError = ""
            currentPage = presetsPage
        } else {
            soundFontManager.close()
            keys.releaseAll()
            backend.stopMIDIPreview()
            preview = ({})
            requestedPreview = ""
        }
    }
    onActiveChanged: if (!active) keys.releaseAll()
    onCurrentPageChanged: keys?.releaseAll()
    Shortcut {
        sequence: "Escape"
        enabled: !soundFontManager.visible && !optionsMenu.visible
        onActivated: {
            if (midiPanel.currentPresets)
                midiPanel.close()
            else
                midiPanel.currentPage = midiPanel.presetsPage
        }
    }

    function openSoundFonts() {
        soundFontManager.open()
    }

    onHasPresetsChanged: {
        if (visible && !hasPresets) {
            currentPage = presetsPage
            soundFontManager.close()
            setDestination(true)
        }
    }

    function preparePreview() {
        const preset = midiPresets.selected
        if (!preset)
            return false
        if (requestedPreview === selectedPreview && (preview.Ready || preview.Loading))
            return true
        actionError = midiPanel.backend.selectMIDIPreview(preset.font, preset.bank, preset.program)
        if (actionError)
            return false
        requestedPreview = selectedPreview
        preview = midiPanel.backend.midiPreviewStatus()
        return true
    }

    function setDestination(guest) {
        keys.releaseAll()
        preview = ({})
        requestedPreview = ""
        actionError = ""
        guestMode = guest
        if (guest)
            midiPanel.backend.stopMIDIPreview()
    }

    function sendNote(note, velocity) {
        if (!guestMode && velocity > 0 && !preparePreview())
            return false
        const accepted = guestMode ? midiPanel.backend.midiKeyboardNote(midiChannel, note, velocity)
                                   : midiPanel.backend.midiPreviewNote(note, velocity)
        if (!accepted && velocity > 0) {
            if (guestMode)
                actionError = qsTr("The machine is not accepting MIDI input.")
            else {
                preview = midiPanel.backend.midiPreviewStatus()
                actionError = preview.Error || qsTr("Could not play the preview.")
            }
        } else if (velocity > 0) {
            actionError = ""
        }
        return accepted
    }

    function updateMix(changes) {
        const next = Object.assign({}, midiPanel.backend.midiMix, changes)
        if (changes.bankSelect === undefined)
            delete next.bankSelect
        midiPanel.backend.setMIDIMix(next)
    }

    function updateParameter(group, key, value) {
        const parameters = Object.assign({}, midiPanel.backend.midiMix[group])
        parameters[key] = value
        midiPanel.updateMix({ [group]: parameters })
    }

    Timer {
        interval: 100
        repeat: true
        running: midiPanel.visible && !midiPanel.guestMode && !!midiPanel.preview.Loading
        onTriggered: midiPanel.preview = midiPanel.backend.midiPreviewStatus()
    }

    header: ToolBar {
        leftPadding: 12
        rightPadding: 10
        contentItem: RowLayout {
            Label {
                Layout.fillWidth: true
                text: midiPanel.engineName
                font.pixelSize: 17
                font.bold: true
            }
            ActionButton {
                visible: !midiPanel.currentPresets
                text: qsTranslate("SessionWindow", "Presets")
                onClicked: midiPanel.currentPage = midiPanel.presetsPage
            }
            Label {
                visible: !midiPanel.currentPresets
                text: midiPanel.currentPage === midiPanel.channelsPage ? qsTr("Channels")
                      : qsTranslate("SessionWindow", "Settings")
                font.bold: true
            }
            ToolbarButton {
                id: optionsButton
                objectName: "midiSynthOptions"
                visible: midiPanel.fluidSynth
                symbol: ToolbarIcon.Settings
                text: qsTranslate("SessionWindow", "Settings")
                onClicked: optionsMenu.open()
                Menu {
                    id: optionsMenu
                    y: parent.height
                    MenuItem {
                        text: qsTranslate("SessionWindow", "Settings")
                        onTriggered: midiPanel.currentPage = midiPanel.settingsPage
                    }
                    MenuItem {
                        text: qsTr("Channels")
                        onTriggered: midiPanel.currentPage = midiPanel.channelsPage
                    }
                    MenuItem {
                        text: qsTr("Manage SoundFonts…")
                        onTriggered: midiPanel.openSoundFonts()
                    }
                }
            }
        }
    }

    SettingsWindow {
        id: soundFontManager
        objectName: "midiSoundFontManager"
        transientParent: midiPanel
        width: 540
        title: qsTr("Manage SoundFonts")
        body: ScrollView {
            clip: true
            contentWidth: availableWidth
            implicitHeight: sessionSoundFonts.implicitHeight
            SessionSoundFonts {
                id: sessionSoundFonts
                width: parent ? parent.width : 0
                backend: midiPanel.backend
                monitoring: midiPanel.visible && midiPanel.fluidSynth
            }
        }
    }

    ColumnLayout {
        anchors.fill: parent
        anchors.margins: 12
        spacing: 8

        GridLayout {
            Layout.fillWidth: true
            Layout.minimumWidth: 0
            visible: midiPanel.hasPresets
            columns: midiPanel.width >= 680 ? 2 : 1
            MidiMixControls {
                Layout.fillWidth: true
                Layout.minimumWidth: 0
                compact: true
                showEffects: false
                levelLabel: midiPanel.width < 510 ? qsTr("Machine MIDI") : qsTr("Machine MIDI level")
                muteLabel: midiPanel.width < 510 ? qsTr("Mute") : qsTr("Mute machine MIDI")
                gainDB: midiPanel.backend.midiMix.gainDB
                muted: midiPanel.backend.midiMix.muted
                reverb: midiPanel.backend.midiMix.reverb
                chorus: midiPanel.backend.midiMix.chorus
                onGainEdited: gain => midiPanel.updateMix({ gainDB: gain })
                onMuteEdited: mute => midiPanel.updateMix({ muted: mute })
            }
            ActionButton {
                visible: !!midiPanel.backend.midiMix.munt
                enabled: !midiPanel.backend.paused
                text: qsTranslate("MidiDiagnostics", "All Sound Off")
                onClicked: midiPanel.backend.silenceMIDI()
            }
        }

        StackLayout {
            Layout.fillWidth: true
            Layout.fillHeight: true
            Layout.minimumWidth: 0
            Layout.minimumHeight: 0
            visible: midiPanel.hasPresets
            currentIndex: midiPanel.currentPage

            MidiPresetBrowser {
                id: midiPresets
                backend: midiPanel.backend
                monitoring: midiPanel.visible && midiPanel.currentPresets && midiPanel.hasPresets
                showSoundFonts: midiPanel.fluidSynth
                compact: midiPanel.width < 675
                revision: sessionSoundFonts.state.Revision || 0
                onPresetChanged: midiPanel.actionError = ""
            }

            ScrollView {
                clip: true
                contentWidth: availableWidth
                ColumnLayout {
                    width: parent ? parent.width : 0
                    spacing: 9

                    RowLayout {
                        Layout.fillWidth: true
                        visible: midiPanel.fluidSynth
                        Label {
                            Layout.fillWidth: true
                            text: qsTranslate("MachineFields", "Bank Select")
                        }
                        Label {
                            visible: midiPanel.backend.midiMix.appliedBankSelect !== midiPanel.backend.midiMix.bankSelect
                            text: qsTranslate("SessionWindow", "Active mode %1").arg(midiPanel.backend.midiMix.appliedBankSelect)
                        }
                        ComboBox {
                            objectName: "midiBankSelect"
                            Accessible.name: qsTranslate("MachineFields", "Bank Select")
                            model: ["GS", "GM", "XG", "MMA"]
                            currentIndex: model.indexOf(midiPanel.backend.midiMix.bankSelect)
                            displayText: currentIndex >= 0 ? currentText : midiPanel.backend.midiMix.appliedBankSelect
                            onActivated: midiPanel.updateMix({ bankSelect: currentText })
                        }
                    }
                    ReverbControls {
                        Layout.fillWidth: true
                        visible: midiPanel.fluidSynth
                        hasSwitch: true
                        effectEnabled: !!midiPanel.backend.midiMix.reverb
                        parameters: midiPanel.backend.midiMix.reverbParameters
                        onEffectToggled: value => midiPanel.updateMix({ reverb: value })
                        onParameterEdited: (key, value) => midiPanel.updateParameter("reverbParameters", key, value)
                    }
                    ChorusControls {
                        Layout.fillWidth: true
                        visible: midiPanel.fluidSynth
                        hasSwitch: true
                        effectEnabled: !!midiPanel.backend.midiMix.chorus
                        parameters: midiPanel.backend.midiMix.chorusParameters
                        onEffectToggled: value => midiPanel.updateMix({ chorus: value })
                        onParameterEdited: (key, value) => midiPanel.updateParameter("chorusParameters", key, value)
                    }
                    MidiQualityControls {
                        Layout.fillWidth: true
                        visible: midiPanel.fluidSynth
                        polyphony: midiPanel.backend.midiMix.polyphony
                        interpolation: midiPanel.backend.midiMix.interpolation
                        modes: midiPanel.backend.midiInterpolationModes
                        onPolyphonyEdited: value => midiPanel.updateMix({ polyphony: value })
                        onInterpolationEdited: value => midiPanel.updateMix({ interpolation: value })
                    }
                    Label {
                        Layout.fillWidth: true
                        visible: midiPanel.backend.midiMix.synthError
                        wrapMode: Text.Wrap
                        text: qsTranslate("SessionWindow", "FluidSynth could not apply the synthesizer settings.")
                    }
                }
            }

            ScrollView {
                clip: true
                contentWidth: availableWidth
                MidiDiagnostics {
                    width: parent ? parent.width : 0
                    backend: midiPanel.backend
                    monitoring: midiPanel.visible && midiPanel.currentPage === midiPanel.channelsPage && midiPanel.fluidSynth
                }
            }

        }

        Item { Layout.fillHeight: true; visible: !midiPanel.hasPresets }

        Rectangle {
            id: performance
            objectName: "midiPerformancePanel"
            Layout.fillWidth: true
            Layout.minimumWidth: 0
            implicitHeight: performanceLayout.implicitHeight + 20
            visible: midiPanel.currentPresets || midiPanel.currentPage === midiPanel.settingsPage
            radius: 8
            color: ControlColors.tint(midiPanel.palette.window, midiPanel.palette.highlight, 0.06)
            border.color: ControlColors.outline(color, midiPanel.palette.windowText)

            ColumnLayout {
                id: performanceLayout
                anchors.fill: parent
                anchors.margins: 10
                spacing: 7

                RowLayout {
                    Layout.fillWidth: true
                    spacing: 8
                    ColumnLayout {
                        Layout.fillWidth: true
                        Layout.minimumWidth: 0
                        spacing: 2
                        Label {
                            id: playingTitle
                            objectName: "midiPlayingTitle"
                            Layout.fillWidth: true
                            elide: Text.ElideRight
                            font.bold: true
                            text: midiPanel.guestMode ? midiPanel.backend.title || qsTr("Machine MIDI IN")
                                                     : midiPresets.selected?.name || qsTr("Choose a preset")
                            ToolTip.visible: truncated && titleHover.hovered
                            ToolTip.text: text
                            HoverHandler { id: titleHover }
                        }
                        Label {
                            id: playingDetails
                            objectName: "midiPlayingDetails"
                            Layout.fillWidth: true
                            visible: !!text
                            elide: Text.ElideRight
                            color: midiPanel.palette.text
                            opacity: 0.8
                            font.pixelSize: 12
                            text: {
                                if (midiPanel.guestMode)
                                    return qsTr("MIDI IN · Channel %1").arg(midiPanel.midiChannel + 1)
                                const preset = midiPresets.selected
                                if (!preset)
                                    return ""
                                if (midiPanel.fluidSynth)
                                    return qsTr("%1 · %2:%3").arg(midiPresets.selectedSource).arg(preset.bank).arg(preset.program)
                                const rom = midiPanel.backend.midiMix.romDescription || "Munt"
                                return qsTr("%1 · Program %2").arg(rom).arg(preset.program)
                            }
                            ToolTip.visible: truncated && detailsHover.hovered
                            ToolTip.text: text
                            HoverHandler { id: detailsHover }
                        }
                    }
                    ComboBox {
                        objectName: "midiKeyboardDestination"
                        visible: midiPanel.hasPresets
                        Layout.preferredWidth: midiPanel.width < 510 ? 157 : 188
                        Layout.minimumWidth: 0
                        Accessible.name: qsTr("Keyboard destination")
                        model: [qsTr("Audition"), qsTr("Machine MIDI IN")]
                        currentIndex: midiPanel.guestMode ? 1 : 0
                        onActivated: midiPanel.setDestination(currentIndex === 1)
                    }
                    ToolButton {
                        objectName: "midiKeyboardToggle"
                        visible: midiPanel.hasPresets
                        checkable: true
                        checked: midiPanel.keyboardExpanded
                        text: checked ? "▾" : "▸"
                        Accessible.name: qsTr("Keyboard")
                        ToolTip.visible: hovered
                        ToolTip.text: midiPanel.keyboardExpanded ? qsTr("Hide keyboard") : qsTr("Show keyboard")
                        onClicked: midiPanel.keyboardExpanded = checked
                    }
                }

                GridLayout {
                    Layout.fillWidth: true
                    Layout.minimumWidth: 0
                    columns: midiPanel.guestMode && midiPanel.width < 540 ? 2 : 3
                    visible: keys.visible
                    columnSpacing: 12
                    RowLayout {
                        spacing: 3
                        Label {
                            Layout.rightMargin: 3
                            text: qsTr("Octave")
                        }
                        ToolButton {
                            objectName: "midiOctaveDown"
                            text: "−"
                            Accessible.name: qsTr("Octave down")
                            enabled: keys.octave > -1
                            onClicked: keys.octave--
                        }
                        Label {
                            objectName: "midiOctaveLabel"
                            Layout.preferredWidth: 30
                            horizontalAlignment: Text.AlignHCenter
                            font.bold: true
                            text: "C" + keys.octave
                        }
                        ToolButton {
                            objectName: "midiOctaveUp"
                            text: "+"
                            Accessible.name: qsTr("Octave up")
                            enabled: keys.octave < 8
                            onClicked: keys.octave++
                        }
                    }
                    RowLayout {
                        Label { text: qsTr("Velocity") }
                        SpinBox {
                            objectName: "midiKeyboardVelocity"
                            Layout.minimumWidth: 68
                            Layout.preferredWidth: 82
                            Accessible.name: qsTr("Velocity")
                            from: 1
                            to: 127
                            value: keys.velocity
                            onValueModified: keys.velocity = value
                        }
                    }
                    RowLayout {
                        visible: midiPanel.guestMode
                        Label { text: qsTr("MIDI channel") }
                        SpinBox {
                            objectName: "midiKeyboardChannel"
                            Layout.minimumWidth: 68
                            Layout.preferredWidth: 82
                            Accessible.name: qsTr("MIDI channel")
                            from: 1
                            to: 16
                            value: midiPanel.midiChannel + 1
                            onValueModified: {
                                keys.releaseAll()
                                midiPanel.midiChannel = value - 1
                            }
                        }
                    }
                }
                MidiKeyboard {
                    id: keys
                    Layout.fillWidth: true
                    Layout.minimumWidth: 0
                    Layout.preferredHeight: midiPanel.height >= 580 || !midiPanel.hasPresets ? 96 : 72
                    visible: midiPanel.keyboardExpanded || !midiPanel.hasPresets
                    enabled: midiPanel.canPlay
                    accent: midiPanel.palette.highlight
                    sendNote: (note, velocity) => midiPanel.sendNote(note, velocity)
                    releaseNotes: () => midiPanel.backend.releaseMIDIKeyboard()
                    physicalStep: scan => midiPanel.backend.midiPianoKey(scan)
                }
                Label {
                    Layout.fillWidth: true
                    Layout.minimumWidth: 0
                    visible: keys.visible
                    text: midiPanel.actionError || midiPanel.selectedPreviewStatus.Error ||
                          (midiPanel.selectedPreviewStatus.Loading ? qsTr("Loading instrument…")
                           : midiPanel.guestMode && midiPanel.backend.paused ? qsTr("Resume the machine to play MIDI IN.")
                           : keys.activeFocus ? qsTr("Computer keyboard active")
                           : qsTr("Click the piano to play with the computer keyboard."))
                    font.bold: !!(midiPanel.actionError || midiPanel.selectedPreviewStatus.Error)
                    font.pixelSize: 12
                    wrapMode: Text.WordWrap
                    maximumLineCount: 2
                    elide: Text.ElideRight
                }
            }
        }
    }
}
