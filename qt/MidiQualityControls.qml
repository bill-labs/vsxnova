pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

SettingsGroup {
    id: controls
    required property int polyphony
    required property var interpolation
    required property var modes
    signal polyphonyEdited(int value)
    signal interpolationEdited(var value)
    title: qsTr("Synthesis quality")

    contentItem: ColumnLayout {
        RowLayout {
            Layout.fillWidth: true
            Label {
                Layout.fillWidth: true
                text: qsTr("Voice limit")
            }
            SpinBox {
                objectName: "midiPolyphony"
                Accessible.name: qsTr("Voice limit")
                from: 1
                to: 1024
                editable: true
                value: controls.polyphony
                onValueModified: controls.polyphonyEdited(value)
            }
        }
        RowLayout {
            Layout.fillWidth: true
            Label {
                Layout.fillWidth: true
                text: qsTr("Interpolation")
            }
            ComboBox {
                objectName: "midiInterpolation"
                implicitContentWidthPolicy: ComboBox.WidestText
                Accessible.name: qsTr("Interpolation")
                model: controls.modes.map(mode => ({
                    label: qsTranslate("MidiQualityControls", mode.Label), value: mode.Value
                }))
                textRole: "label"
                valueRole: "value"
                currentIndex: model.findIndex(mode => mode.value === controls.interpolation)
                onActivated: controls.interpolationEdited(currentValue)
            }
        }
    }
}
