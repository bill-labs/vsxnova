pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

SettingsGroup {
    id: controls
    objectName: "soundFontSettings"
    required property var fonts
    required property int maximum
    required property int maximumOffset
    required property var saveFonts
    property int currentIndex: 0
    signal browseRequested(string path)
    title: qsTr("SoundFonts")

    function replaceFonts(next, selection) {
        if (saveFonts(next))
            currentIndex = Math.max(0, Math.min(selection, next.length - 1))
    }

    function addFont(path) {
        if (path && fonts.length < maximum)
            replaceFonts([...fonts, { path: path }], fonts.length)
    }

    function moveFont(step) {
        const target = currentIndex + step
        const next = fonts.slice()
        const font = next.splice(currentIndex, 1)[0]
        next.splice(target, 0, font)
        replaceFonts(next, target)
    }

    function removeFont() {
        const next = fonts.slice()
        next.splice(currentIndex, 1)
        replaceFonts(next, currentIndex)
    }

    contentItem: ColumnLayout {
        RowLayout {
            Layout.fillWidth: true
            visible: controls.fonts.length > 0
            Label {
                Layout.fillWidth: true
                visible: controls.fonts.length > 1
                wrapMode: Text.Wrap
                text: qsTr("The first SoundFont has priority for matching presets.")
            }
            Item { Layout.fillWidth: true; visible: controls.fonts.length === 1 }
            Label {
                Layout.preferredWidth: 135
                text: qsTr("Bank offset")
            }
        }
        Repeater {
            model: controls.fonts
            delegate: RowLayout {
                id: row
                required property int index
                required property var modelData
                readonly property string name: modelData.path.split("/").pop()
                Layout.fillWidth: true

                ItemDelegate {
                    objectName: "soundFontRow-" + row.index
                    Layout.fillWidth: true
                    Accessible.name: row.modelData.path
                    highlighted: row.index === controls.currentIndex
                    text: row.name
                    onClicked: controls.currentIndex = row.index
                    ToolTip.visible: hovered
                    ToolTip.text: row.modelData.path
                }
                SpinBox {
                    objectName: "soundFontOffset-" + row.index
                    Layout.preferredWidth: 135
                    Accessible.name: qsTr("Bank offset for %1").arg(row.name)
                    from: -controls.maximumOffset
                    to: controls.maximumOffset
                    editable: true
                    value: row.modelData.bankOffset ?? 0
                    onValueModified: {
                        const next = controls.fonts.slice()
                        next[row.index] = { path: row.modelData.path, bankOffset: value }
                        controls.replaceFonts(next, row.index)
                    }
                }
            }
        }
        RowLayout {
            Layout.fillWidth: true
            ActionButton {
                objectName: "addSoundFont"
                text: qsTr("Add…")
                enabled: controls.fonts.length < controls.maximum
                onClicked: controls.browseRequested(controls.fonts[controls.currentIndex]?.path || "")
            }
            ActionButton {
                objectName: "moveSoundFontUp"
                text: qsTr("Move up")
                enabled: controls.currentIndex > 0
                onClicked: controls.moveFont(-1)
            }
            ActionButton {
                objectName: "moveSoundFontDown"
                text: qsTr("Move down")
                enabled: controls.currentIndex + 1 < controls.fonts.length
                onClicked: controls.moveFont(1)
            }
            ActionButton {
                objectName: "removeSoundFont"
                text: qsTr("Remove")
                enabled: controls.fonts.length > 0
                onClicked: controls.removeFont()
            }
        }
    }
}
