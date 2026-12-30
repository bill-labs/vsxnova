pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

SettingsGroup {
    id: controls
    required property var parameters
    property bool hasSwitch: false
    property bool effectEnabled: true
    signal effectToggled(bool enabled)
    signal parameterEdited(string key, var value)
    title: qsTr("Chorus settings")

    label: RowLayout {
        x: controls.leftPadding
        width: controls.availableWidth
        Label { Layout.fillWidth: true; text: controls.title; font.bold: controls.hasSwitch }
        Switch {
            visible: controls.hasSwitch
            objectName: "midiChorus"
            Accessible.name: controls.title
            checked: controls.effectEnabled
            onToggled: controls.effectToggled(checked)
        }
    }

    contentItem: ColumnLayout {
        EffectParameterFields {
            Layout.fillWidth: true
            enabled: !controls.hasSwitch || controls.effectEnabled
            parameters: controls.parameters
            definitions: [
                { key: "chorus-depth", label: qsTr("Depth (ms)"), maximum: 256 },
                { key: "chorus-speed", label: qsTr("Speed (Hz)"), minimum: 0.1, maximum: 5 },
                { key: "chorus-level", label: qsTr("Effect level"), maximum: 10 },
                { key: "chorus-voices", label: qsTr("Voices"), maximum: 99, wholeNumber: true }
            ]
            onParameterEdited: (key, value) => controls.parameterEdited(key, value)
        }
        RowLayout {
            Layout.fillWidth: true
            enabled: !controls.hasSwitch || controls.effectEnabled
            Label {
                Layout.fillWidth: true
                text: qsTr("Waveform")
            }
            ComboBox {
                objectName: "chorus-waveform"
                Accessible.name: qsTr("Waveform")
                model: [
                    { label: qsTr("Sine"), key: "sine" },
                    { label: qsTr("Triangle"), key: "triangle" }
                ]
                textRole: "label"
                valueRole: "key"
                currentIndex: controls.parameters["chorus-waveform"] === "triangle" ? 1 : 0
                onActivated: controls.parameterEdited("chorus-waveform", currentValue)
            }
        }
    }
}
