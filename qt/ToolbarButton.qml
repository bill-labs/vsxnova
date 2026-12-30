import QtQuick
import QtQuick.Controls

ToolButton {
    id: button

    required property int symbol
    property bool selected: false
    property bool nativeToolTip: true
    property int glyphSize: 18
    property string shortcut: ""

    implicitWidth: 32
    implicitHeight: 32
    padding: 0
    hoverEnabled: true
    Accessible.name: text
    ToolTip.visible: nativeToolTip && hovered
    ToolTip.delay: 450
    ToolTip.text: text

    background: Rectangle {
        radius: 5
        color: button.down ? Qt.alpha(button.palette.buttonText, 0.16)
             : button.selected ? Qt.alpha(button.palette.highlight, 0.22)
             : button.hovered || button.visualFocus ? Qt.alpha(button.palette.buttonText, 0.08) : "transparent"
        border.color: button.visualFocus ? button.palette.highlight : "transparent"
    }
    contentItem: Item {
        ToolbarIcon {
            anchors.centerIn: parent
            symbol: button.symbol
            ink: button.palette.buttonText
            width: button.glyphSize
            height: width
            opacity: button.enabled ? 1 : 0.42
        }
    }
}
