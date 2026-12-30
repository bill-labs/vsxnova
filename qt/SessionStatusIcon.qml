import QtQuick
import QtQuick.Controls

Control {
    id: indicator

    required property int symbol
    required property string description
    property color accent: "transparent"
    property bool locked: false
    property int glyphSize: 18
    property bool dimmed: false
    property bool hintAbove: true
    property QtObject hintGroup: null

    implicitWidth: 28
    implicitHeight: 24
    padding: 3
    hoverEnabled: true

    Accessible.role: Accessible.StaticText
    Accessible.name: description
    SessionToolTip {
        parent: indicator
        hintGroup: indicator.hintGroup
        above: indicator.hintAbove
        canShow: indicator.visible && indicator.enabled
        pointerOver: indicator.hovered
        text: indicator.description
    }

    contentItem: Item {
        ToolbarIcon {
            anchors.centerIn: parent
            width: indicator.glyphSize
            height: width
            symbol: indicator.symbol
            opacity: indicator.dimmed ? 0.48 : 1
            ink: indicator.palette.windowText
        }
        Rectangle {
            visible: indicator.locked || indicator.accent.a > 0
            anchors.right: parent.right
            anchors.bottom: parent.bottom
            anchors.rightMargin: -2
            anchors.bottomMargin: -2
            width: indicator.locked ? 12 : 7
            height: width
            radius: width / 2
            color: indicator.locked ? indicator.palette.base : indicator.accent
            border.color: indicator.palette.base

            ToolbarIcon {
                visible: indicator.locked
                anchors.centerIn: parent
                width: 11
                height: 11
                symbol: ToolbarIcon.Locked
                ink: indicator.palette.windowText
            }
        }
    }
}
