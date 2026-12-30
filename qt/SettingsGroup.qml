import QtQuick
import QtQuick.Controls
import "ControlColors.js" as ControlColors

GroupBox {
    id: group

    background: Rectangle {
        y: group.topPadding - group.padding
        width: group.width
        height: group.height - y
        radius: 5
        color: group.palette.base
        border.color: ControlColors.outline(color, group.palette.text)
    }
}
