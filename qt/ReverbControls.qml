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
    signal parameterEdited(string key, real value)
    title: qsTr("Reverb settings")

    label: RowLayout {
        x: controls.leftPadding
        width: controls.availableWidth
        Label { Layout.fillWidth: true; text: controls.title; font.bold: controls.hasSwitch }
        Switch {
            visible: controls.hasSwitch
            objectName: "midiReverb"
            Accessible.name: controls.title
            checked: controls.effectEnabled
            onToggled: controls.effectToggled(checked)
        }
    }

    contentItem: EffectParameterFields {
        enabled: !controls.hasSwitch || controls.effectEnabled
        parameters: controls.parameters
        definitions: [
            { key: "reverb-room-size", label: qsTr("Room size"), maximum: 1 },
            { key: "reverb-damp", label: qsTr("Damping"), maximum: 1 },
            { key: "reverb-width", label: qsTr("Stereo width"), maximum: 100 },
            { key: "reverb-level", label: qsTr("Effect level"), maximum: 1 }
        ]
        onParameterEdited: (key, value) => controls.parameterEdited(key, value)
    }
}
