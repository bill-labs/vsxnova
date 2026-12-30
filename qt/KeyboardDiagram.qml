pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import "ControlColors.js" as ControlColors

ActionDialog {
    id: diagram
    objectName: "keyboardDiagram"
    required property var rows
    title: qsTr("Keyboard map")
    modal: true
    standardButtons: Dialog.Close

    SystemPalette { id: colors }

    component KeyRows: ColumnLayout {
        id: section
        required property var rows
        spacing: 4

        Repeater {
            model: section.rows
            delegate: RowLayout {
                id: keyRow
                required property var modelData
                spacing: 4

                Repeater {
                    model: keyRow.modelData
                    delegate: Rectangle {
                        id: keycap
                        required property var modelData
                        Layout.preferredWidth: board.keyWidth * modelData.Width
                        Layout.preferredHeight: 34
                        radius: 4
                        color: colors.button
                        border.color: ControlColors.outline(color, colors.buttonText)
                        Accessible.name: modelData.Legend + ": " + (modelData.Hosts || []).join(", ")

                        Column {
                            anchors.fill: parent
                            anchors.margins: 2
                            Label {
                                width: parent.width
                                horizontalAlignment: Text.AlignHCenter
                                textFormat: Text.PlainText
                                text: keycap.modelData.Legend
                                font.pixelSize: 11
                                font.weight: Font.DemiBold
                                fontSizeMode: Text.HorizontalFit
                                minimumPixelSize: 8
                                elide: Text.ElideRight
                            }
                            Label {
                                width: parent.width
                                horizontalAlignment: Text.AlignHCenter
                                textFormat: Text.PlainText
                                text: (keycap.modelData.Hosts?.[0] || "—").replace(/^Numpad /, "Num ")
                                font.pixelSize: 9
                                fontSizeMode: Text.HorizontalFit
                                minimumPixelSize: 8
                                elide: Text.ElideRight
                            }
                        }
                        HoverHandler { id: hover }
                        ToolTip.visible: hover.hovered
                        ToolTip.text: keycap.modelData.Hosts?.join(", ") || qsTr("No host key assigned")
                    }
                }
            }
        }
    }

    contentItem: ScrollView {
        id: viewport
        implicitHeight: board.implicitHeight + 14
        contentWidth: Math.max(availableWidth, 725)
        clip: true

        RowLayout {
            id: board
            width: viewport.contentWidth
            readonly property real keyWidth: (width - 100) / 19
            spacing: 14

            KeyRows {
                Layout.alignment: Qt.AlignTop
                rows: diagram.rows.slice(0, -5)
            }
            KeyRows {
                Layout.alignment: Qt.AlignTop
                Layout.topMargin: 38
                rows: diagram.rows.slice(-5)
            }
        }
    }
}
