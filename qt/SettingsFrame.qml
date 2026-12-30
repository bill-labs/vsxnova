pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import "ControlColors.js" as ControlColors

Frame {
    id: frame

    default property alias controls: rows.data

    Layout.fillWidth: true
    Layout.minimumWidth: 0
    padding: 8
    spacing: 8

    background: Rectangle {
        radius: 5
        color: frame.palette.base
        border.color: ControlColors.outline(color, frame.palette.text)
    }

    contentItem: ColumnLayout {
        id: rows
        spacing: frame.spacing
    }
}
