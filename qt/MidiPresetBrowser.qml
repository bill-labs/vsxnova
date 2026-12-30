pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

RowLayout {
    id: browser
    required property var backend
    required property bool monitoring
    required property bool showSoundFonts
    required property int revision
    property bool compact: false
    property var state: ({})
    property var fonts: []
    property int fontIndex: -1
    property var selected: null
    property bool refreshing: false
    readonly property bool multipleFonts: showSoundFonts && fonts.length > 1
    readonly property bool showLibrary: multipleFonts && !compact
    readonly property var sources: [qsTr("All SoundFonts"), ...fonts]
    readonly property string selectedSource: showSoundFonts && selected ? fonts[selected.font] || "" : ""
    signal presetChanged(var preset)
    spacing: 10

    function identify(preset) {
        return preset ? [preset.font, preset.bank, preset.program].join(":") : ""
    }

    function choose(preset) {
        if (identify(selected) === identify(preset))
            return
        selected = preset
        presetChanged(preset)
    }

    function selectFont(index) {
        if (fontIndex === index)
            return
        fontIndex = index
        delay.stop()
        refresh(true)
    }

    function refresh(selectFirst) {
        const previous = identify(selected)
        refreshing = true
        const next = backend.midiPresets(search.text, fontIndex)
        const names = next.Fonts || []
        if (fonts.length !== names.length || names.some((name, i) => fonts[i] !== name))
            fonts = names
        state = next
        const rows = state.Presets || []
        const index = rows.findIndex(preset => identify(preset) === previous)
        results.currentIndex = index >= 0 ? index : selectFirst && rows.length ? 0 : -1
        refreshing = false
        if (results.currentIndex >= 0) {
            choose(rows[results.currentIndex])
            results.positionViewAtIndex(results.currentIndex, ListView.Contain)
        } else {
            results.positionViewAtBeginning()
        }
    }

    function resetFilters() {
        delay.stop()
        selected = null
        state = ({})
        fontIndex = -1
        search.clear()
        if (monitoring)
            refresh(true)
    }

    onMonitoringChanged: {
        if (monitoring)
            refresh(true)
        else
            delay.stop()
    }
    onRevisionChanged: resetFilters()

    Timer {
        id: delay
        interval: 120
        onTriggered: browser.refresh(false)
    }

    Timer {
        interval: 100
        repeat: true
        running: browser.monitoring && !!browser.state.Loading
        onTriggered: browser.refresh(true)
    }

    Rectangle {
        objectName: "midiSoundFontLibrary"
        visible: browser.showLibrary
        Layout.preferredWidth: 188
        Layout.minimumWidth: 150
        Layout.fillHeight: true
        radius: 6
        color: browser.palette.alternateBase

        ColumnLayout {
            anchors.fill: parent
            anchors.margins: 6
            spacing: 5
            Label {
                Layout.fillWidth: true
                Layout.margins: 5
                text: qsTr("SoundFont")
                font.bold: true
            }
            ListView {
                id: library
                objectName: "midiSoundFontSources"
                Layout.fillWidth: true
                Layout.fillHeight: true
                clip: true
                activeFocusOnTab: true
                currentIndex: browser.fontIndex + 1
                model: browser.sources
                ScrollBar.vertical: ScrollBar {}
                Keys.onUpPressed: browser.selectFont(Math.max(-1, browser.fontIndex - 1))
                Keys.onDownPressed: browser.selectFont(Math.min(browser.fonts.length - 1, browser.fontIndex + 1))
                delegate: ItemDelegate {
                    id: source
                    required property int index
                    required property string modelData
                    objectName: "midiSoundFontSource-" + index
                    width: library.width
                    height: 32
                    text: modelData
                    highlighted: browser.fontIndex === index - 1
                    hoverEnabled: true
                    onClicked: {
                        library.forceActiveFocus()
                        browser.selectFont(index - 1)
                    }
                    contentItem: Label {
                        text: source.text
                        elide: Text.ElideRight
                        verticalAlignment: Text.AlignVCenter
                        color: source.highlighted ? source.palette.highlightedText : source.palette.text
                    }
                    ToolTip.visible: hovered && contentItem.truncated
                    ToolTip.text: text
                }
            }
        }
    }

    ColumnLayout {
        id: content
        Layout.fillWidth: true
        Layout.fillHeight: true
        Layout.minimumWidth: 0
        spacing: 7

        readonly property bool showSourceColumn: browser.multipleFonts && browser.fontIndex < 0 && width >= 480
        readonly property int bankWidth: Math.max(50, bankMetrics.advanceWidth + 6)
        readonly property int programWidth: Math.max(58, programMetrics.advanceWidth + 6)

        ComboBox {
            id: fontPicker
            objectName: "midiPresetSoundFont"
            visible: browser.multipleFonts && !browser.showLibrary
            Layout.fillWidth: true
            Layout.minimumWidth: 0
            Accessible.name: qsTr("Filter by SoundFont")
            model: browser.sources
            currentIndex: browser.fontIndex + 1
            onActivated: browser.selectFont(currentIndex - 1)
        }
        TextField {
            id: search
            objectName: "midiPresetSearch"
            Layout.fillWidth: true
            Layout.minimumWidth: 0
            placeholderText: browser.showSoundFonts ? qsTr("Filter by name or bank:program")
                                                    : qsTr("Filter by name or program number")
            Accessible.name: placeholderText
            onTextEdited: delay.restart()
            Keys.onDownPressed: results.forceActiveFocus()
        }

        TextMetrics { id: bankMetrics; text: qsTr("Bank"); font: bankHeader.font }
        TextMetrics { id: programMetrics; text: qsTr("Program"); font: programHeader.font }

        Rectangle {
            Layout.fillWidth: true
            implicitHeight: 28
            radius: 5
            color: browser.palette.alternateBase
            RowLayout {
                anchors.fill: parent
                anchors.leftMargin: 10
                anchors.rightMargin: 17
                spacing: 12
                Label {
                    id: bankHeader
                    visible: browser.showSoundFonts
                    Layout.preferredWidth: content.bankWidth
                    horizontalAlignment: Text.AlignRight
                    text: qsTr("Bank")
                    font.bold: true
                }
                Label {
                    id: programHeader
                    Layout.preferredWidth: content.programWidth
                    horizontalAlignment: Text.AlignRight
                    text: qsTr("Program")
                    font.bold: true
                }
                Label { Layout.fillWidth: true; text: qsTr("Preset"); font.bold: true }
                Label {
                    visible: content.showSourceColumn
                    Layout.preferredWidth: 126
                    text: qsTr("SoundFont")
                    font.bold: true
                }
            }
        }

        ListView {
            id: results
            objectName: "midiPresetResults"
            Layout.fillWidth: true
            Layout.fillHeight: true
            Layout.minimumHeight: 36
            clip: true
            focus: true
            activeFocusOnTab: true
            keyNavigationEnabled: activeFocus
            currentIndex: -1
            model: browser.state.Presets || []
            ScrollBar.vertical: ScrollBar { policy: ScrollBar.AlwaysOn }
            onCurrentIndexChanged: {
                if (!browser.refreshing && activeFocus && currentIndex >= 0)
                    browser.choose(model[currentIndex])
            }
            Keys.onReturnPressed: {
                if (currentIndex >= 0)
                    browser.choose(model[currentIndex])
            }
            delegate: ItemDelegate {
                id: row
                required property var modelData
                required property int index
                objectName: "midiPresetRow"
                width: results.width - 11
                height: 30
                leftPadding: 10
                rightPadding: 6
                highlighted: browser.identify(browser.selected) === browser.identify(modelData)
                hoverEnabled: true
                Accessible.name: presetName.text
                onClicked: {
                    results.forceActiveFocus()
                    results.currentIndex = index
                    browser.choose(modelData)
                }
                ToolTip.visible: hovered && (presetName.truncated || browser.multipleFonts)
                ToolTip.text: [presetName.text, browser.showSoundFonts ? browser.fonts[modelData.font] : "",
                               modelData.outOfRange ? qsTr("Outside MIDI range")
                               : modelData.shadowed ? qsTr("Overridden")
                               : modelData.firstMatch ? qsTr("Has priority") : ""].filter(Boolean).join(" · ")
                contentItem: RowLayout {
                    spacing: 12
                    Label {
                        visible: browser.showSoundFonts
                        Layout.preferredWidth: content.bankWidth
                        horizontalAlignment: Text.AlignRight
                        text: row.modelData.bank
                        color: row.highlighted ? row.palette.highlightedText : row.palette.text
                    }
                    Label {
                        Layout.preferredWidth: content.programWidth
                        horizontalAlignment: Text.AlignRight
                        text: row.modelData.program
                        color: row.highlighted ? row.palette.highlightedText : row.palette.text
                    }
                    Label {
                        id: presetName
                        objectName: "midiPresetName"
                        Layout.fillWidth: true
                        elide: Text.ElideRight
                        text: row.modelData.name || qsTr("Unnamed preset")
                        color: row.highlighted ? row.palette.highlightedText : row.palette.text
                    }
                    Label {
                        visible: content.showSourceColumn
                        Layout.preferredWidth: 126
                        elide: Text.ElideRight
                        text: browser.fonts[row.modelData.font] || ""
                        color: row.highlighted ? row.palette.highlightedText : row.palette.text
                    }
                }
            }
            Label {
                anchors.centerIn: parent
                width: Math.max(0, parent.width - 16)
                horizontalAlignment: Text.AlignHCenter
                wrapMode: Text.Wrap
                visible: results.count === 0
                text: browser.state.Error || (browser.state.Loading ? qsTr("Loading presets…") : qsTr("No matching presets."))
            }
        }
    }
}
