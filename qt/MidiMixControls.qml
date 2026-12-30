pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

ColumnLayout {
    id: controls

    required property real gainDB
    required property bool muted
    required property bool reverb
    required property bool chorus
    property bool showEffects: true
    property bool compact: false
    property string levelLabel: qsTr("MIDI level")
    property string muteLabel: qsTr("Mute MIDI")

    signal gainEdited(real gainDB)
    signal muteEdited(bool muted)
    signal reverbEdited(bool enabled)
    signal chorusEdited(bool enabled)

    GridLayout {
        Layout.fillWidth: true
        columns: controls.compact ? 2 : 1
        RowLayout {
            Layout.fillWidth: true
            Label { text: controls.levelLabel }
            Slider {
                id: fader
                objectName: "midiGain"
                Layout.fillWidth: true
                Layout.minimumWidth: 48
                Accessible.name: controls.levelLabel
                from: -24
                to: 24
                stepSize: 0.5
                value: controls.gainDB
                onMoved: controls.gainEdited(value)
            }
            Label {
                Layout.preferredWidth: 65
                horizontalAlignment: Text.AlignRight
                text: qsTr("%1 dB").arg(Number(fader.value.toFixed(1)))
            }
        }
        CheckBox {
            objectName: "midiMute"
            text: controls.muteLabel
            checked: controls.muted
            onToggled: controls.muteEdited(checked)
        }
    }

    CheckBox {
        objectName: "midiReverb"
        visible: controls.showEffects
        text: qsTr("Reverb")
        checked: controls.reverb
        onToggled: controls.reverbEdited(checked)
    }

    CheckBox {
        objectName: "midiChorus"
        visible: controls.showEffects
        text: qsTr("Chorus")
        checked: controls.chorus
        onToggled: controls.chorusEdited(checked)
    }
}
