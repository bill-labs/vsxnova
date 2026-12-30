pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Shapes

ToolTip {
    id: tip

    required property QtObject hintGroup
    property bool pointerOver: false
    property bool keyboardFocus: false
    property bool canShow: true
    property bool above: false
    readonly property bool requested: !!hintGroup && canShow && (pointerOver || keyboardFocus) && !!text
    readonly property Item overlay: Overlay.overlay
    readonly property int arrowHeight: 6
    readonly property int edgeMargin: 8
    readonly property color bubbleColor: "#252d39"
    readonly property real anchorX: parent ? parent.width / 2 : 0
    readonly property real arrowX: Math.max(12, Math.min(width - 12, anchorX - x))
    property real anchorInOverlay: 0

    function claim() {
        if (requested)
            hintGroup.current = tip
    }

    function updateAnchor() {
        if (parent && overlay)
            anchorInOverlay = parent.mapToItem(overlay, anchorX, 0).x
    }

    onPointerOverChanged: {
        if (pointerOver)
            claim()
    }
    onKeyboardFocusChanged: {
        if (keyboardFocus)
            claim()
    }
    onRequestedChanged: {
        if (requested)
            claim()
        else if (hintGroup?.current === tip)
            hintGroup.current = null
    }

    objectName: "sessionToolTip"
    visible: !!hintGroup && hintGroup.allowed && hintGroup.current === tip && !!text
    delay: 450
    timeout: -1
    focus: false
    onAboutToShow: updateAnchor()
    closePolicy: Popup.NoAutoClose
    horizontalPadding: 10
    verticalPadding: 6
    width: Math.min(340, implicitWidth, overlay ? overlay.width - 2 * edgeMargin : 340)
    x: {
        if (!parent || !overlay)
            return anchorX - width / 2
        const left = Math.max(edgeMargin, Math.min(overlay.width - width - edgeMargin, anchorInOverlay - width / 2))
        return anchorX + left - anchorInOverlay
    }
    y: above ? -height - arrowHeight : (parent ? parent.height : 0) + arrowHeight

    Connections {
        target: tip.overlay
        function onWidthChanged() {
            if (tip.visible)
                Qt.callLater(tip.updateAnchor)
        }
    }

    contentItem: Label {
        text: tip.text
        font: tip.font
        color: "#f5f7fa"
        textFormat: Text.PlainText
        wrapMode: Text.Wrap
        Accessible.ignored: true
    }

    background: Item {
        Rectangle {
            anchors.fill: parent
            radius: 7
            color: tip.bubbleColor
        }
        Shape {
            x: tip.arrowX - width / 2
            y: tip.above ? parent.height - 1 : 1 - height
            width: 12
            height: tip.arrowHeight
            ShapePath {
                strokeWidth: -1
                fillColor: tip.bubbleColor
                startX: 0
                startY: tip.above ? 0 : tip.arrowHeight
                PathLine { x: 6; y: tip.above ? tip.arrowHeight : 0 }
                PathLine { x: 12; y: tip.above ? 0 : tip.arrowHeight }
            }
        }
    }
}
