import QtQuick
import QtQuick.Controls
import "ControlColors.js" as ControlColors

Button {
    id: button
    property int labelAlignment: Text.AlignHCenter

    leftPadding: 12
    rightPadding: 12
    topPadding: 7
    bottomPadding: 7
    implicitHeight: Math.max(34, implicitContentHeight + topPadding + bottomPadding)

    contentItem: Label {
        text: button.text
        textFormat: Text.PlainText
        font: button.font
        color: button.highlighted && button.enabled ? button.palette.highlightedText
               : button.checked ? button.palette.highlight : button.palette.buttonText
        opacity: button.enabled ? 1 : 0.55
        horizontalAlignment: button.labelAlignment
        verticalAlignment: Text.AlignVCenter
        elide: Text.ElideRight
    }

    background: Rectangle {
        readonly property bool primary: button.highlighted && button.enabled
        readonly property bool active: button.checked || button.down || button.hovered

        radius: 6
        color: primary ? button.palette.highlight
             : ControlColors.tint(button.palette.button, button.palette.buttonText, active ? 0.14 : 0.08)
        border.width: button.visualFocus ? 2 : 1
        border.color: button.visualFocus || primary ? button.palette.highlight
                      : ControlColors.tint(button.palette.button, button.palette.buttonText, button.enabled ? 0.58 : 0.24)
        opacity: button.down ? 0.8 : 1
    }
}
