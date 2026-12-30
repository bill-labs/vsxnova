pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

ColumnLayout {
    id: region

    required property var backend
    required property var fields
    required property string diagramAction
    required property Item dialogParent
    property var pendingText: ({})
    property bool commitOnBlur: false
    property string error: ""
    property int maxMenuHeight: 420
    property var beforeDiagram: () => true
    signal changed(string key, string value)
    signal edited(string key, string value)
    signal committed()
    signal failed(string message)
    readonly property var inputMode: fields.find(field => field.Key === "keyboard-mode")
    readonly property bool physical: (inputMode?.Effective || inputMode?.Value) === "physical"

    Layout.fillWidth: true
    spacing: 12

    component RegionFields: Repeater {
        delegate: MachineField {
            required property var modelData
            spec: modelData
            backend: region.backend
            error: region.error
            pendingValue: region.pendingText[spec.Key] ?? spec.Value
            commitOnBlur: region.commitOnBlur
            maxMenuHeight: region.maxMenuHeight
            onChanged: (key, value) => region.changed(key, value)
            onEdited: (key, value) => region.edited(key, value)
            onCommitted: region.committed()
        }
    }

    SettingsFrame {
        RegionFields {
            model: region.visible ? region.fields.filter(field => !field.Key.startsWith("keyboard")) : []
        }
    }

    SettingsFrame {
        RegionFields {
            model: region.visible ? region.fields.filter(field => field.Key.startsWith("keyboard")) : []
        }
        Label {
            Layout.fillWidth: true
            visible: !!region.inputMode && !region.inputMode.Choices.some(choice => choice.Value === "shortcut")
            text: qsTr("Choose a machine language with a second alphabet to assign a shortcut.")
            wrapMode: Text.Wrap
        }
        ActionButton {
            objectName: "showKeyboardDiagram"
            visible: region.physical
            text: qsTranslate("MachineSettings", "Show keyboard map")
            onClicked: {
                if (!region.beforeDiagram())
                    return
                const result = region.backend.desktop(region.diagramAction, "", "", "")
                if (result.Error) {
                    region.failed(result.Error)
                    return
                }
                diagram.rows = result.Rows || []
                diagram.open()
            }
        }
    }

    KeyboardDiagram {
        id: diagram
        parent: region.dialogParent
        anchors.centerIn: parent
        width: Math.min(parent.width - 24, 805)
        rows: []
    }
}
