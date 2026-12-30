pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import VSXNova 1.0

RowLayout {
    id: field
    required property var spec
    property bool labeledCheckBox: false
    required property var backend
    property string pendingValue: spec.Value
    property bool commitOnBlur: false
    property int maxMenuHeight: 420
    property string error: ""
    signal changed(string key, string value)
    signal edited(string key, string value)
    signal committed()
    signal browse(string key, string picker)
    readonly property string hint: {
        switch (spec.Key) {
        case "nvram": return qsTranslate("MachineSettings", "Inside the machine folder")
        case "rtc-zone-offset": return "UTC+05:30"
        default: return spec.Placeholder ? qsTranslate("MachineFields", spec.Placeholder) : ""
        }
    }
    readonly property string fieldLabel: qsTranslate("MachineFields", spec.Label)
    readonly property bool toggle: spec.Choices?.length === 2
        && spec.Choices[0].Value === "off" && spec.Choices[1].Value === "on"

    Layout.fillWidth: true
    Layout.minimumWidth: 0
    spacing: 10

    Label {
        visible: !field.toggle || !field.labeledCheckBox
        Layout.preferredWidth: 155
        Layout.maximumWidth: 155
        text: field.fieldLabel
        textFormat: Text.PlainText
        wrapMode: Text.Wrap
    }
    Loader {
        Layout.fillWidth: !field.toggle || field.labeledCheckBox
        Layout.minimumWidth: 0
        sourceComponent: field.spec.Key === "rtc-zone-name" ? zonePicker
                        : field.spec.Key === "keyboard-shortcut" ? shortcutButton
                        : field.toggle ? checkbox : field.spec.Choices?.length ? choices : input
    }
    Item {
        visible: field.toggle && !field.labeledCheckBox
        Layout.fillWidth: true
    }
    Component {
        id: checkbox
        CheckBox {
            objectName: "machineField-" + field.spec.Key
            Accessible.name: field.fieldLabel
            text: field.labeledCheckBox ? field.fieldLabel : ""
            checked: field.spec.Value === "on"
            onToggled: {
                const requested = checked ? "on" : "off"
                checked = Qt.binding(() => field.spec.Value === "on")
                field.changed(field.spec.Key, requested)
            }
        }
    }
    Component {
        id: choices
        ComboBox {
            objectName: "machineField-" + field.spec.Key
            Accessible.name: field.fieldLabel
            textRole: "Label"
            valueRole: "Value"
            model: field.spec.Choices.map(entry => ({
                Value: entry.Value,
                Label: entry.Value === "" && field.spec.InheritedLabel
                    ? qsTr("Default (%1)").arg(qsTranslate("MachineFields", field.spec.InheritedLabel))
                    : qsTranslate("MachineFields", entry.Label)
            }))
            currentIndex: field.spec.Choices.findIndex(entry => entry.Value === field.spec.Value)
            onActivated: {
                const requested = currentValue
                currentIndex = Qt.binding(() => field.spec.Choices.findIndex(entry => entry.Value === field.spec.Value))
                field.changed(field.spec.Key, requested)
            }
        }
    }
    Component {
        id: zonePicker
        TimeZonePicker {
            objectName: "machineField-rtc-zone-name"
            fieldLabel: field.fieldLabel
            zone: field.spec.Value
            regions: field.backend.timeZoneRegions()
            menuHeight: field.maxMenuHeight
            onZoneSelected: zone => field.changed(field.spec.Key, zone)
        }
    }
    Component {
        id: shortcutButton
        ActionButton {
            id: switchKey
            objectName: "machineField-keyboard-shortcut"
            Accessible.name: field.fieldLabel
            text: recorder.recording ? qsTranslate("MachineSettings", "Press a key combination…") : field.spec.Value
            onClicked: recorder.recording = true
            ShortcutRecorder {
                id: recorder
                onRecorded: shortcut => {
                    field.changed(field.spec.Key, shortcut)
                    if (!field.error) {
                        recording = false
                        switchKey.forceActiveFocus()
                    }
                }
            }
        }
    }
    Component {
        id: input
        RowLayout {
            TextField {
                objectName: "machineField-" + field.spec.Key
                Layout.fillWidth: true
                Layout.minimumWidth: 0
                Accessible.name: field.fieldLabel
                text: field.pendingValue
                placeholderText: field.hint
                selectByMouse: true
                ToolTip.visible: hovered && !!field.spec.Automatic && text === field.spec.Value
                ToolTip.text: qsTranslate("MachineSettings", "Found in the ROM folder: %1").arg(field.spec.Value)
                Component.onCompleted: cursorPosition = 0
                onActiveFocusChanged: {
                    if (!activeFocus)
                        cursorPosition = 0
                }
                onTextEdited: field.edited(field.spec.Key, text)
                onEditingFinished: {
                    if (field.commitOnBlur && text !== field.spec.Value)
                        field.changed(field.spec.Key, text)
                }
                onAccepted: field.committed()
            }
            ActionButton {
                visible: !!field.spec.Picker
                text: qsTranslate("MachineSettings", "Browse…")
                onClicked: field.browse(field.spec.Key, field.spec.Picker)
            }
            ActionButton {
                objectName: "downloadSoundROM"
                visible: !!field.spec.Collection
                text: qsTranslate("MachineSettings", "Download ROM collection")
                onClicked: field.browse(field.spec.Key, "collection")
            }
            ActionButton {
                visible: !!field.spec.DownloadURL
                text: qsTr("Download firmware…")
                onClicked: Qt.openUrlExternally(field.spec.DownloadURL)
            }
        }
    }
}
