pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls

ActionButton {
    id: picker

    required property string fieldLabel
    required property string zone
    required property var regions
    required property real menuHeight

    signal zoneSelected(string zone)

    labelAlignment: Text.AlignLeft
    text: zone + " ▾"
    Accessible.name: fieldLabel + ", " + zone
    onClicked: zoneMenu.open()

    function regionLabel(region) {
        switch (region) {
        case "Africa": return qsTr("Africa")
        case "America": return qsTr("Americas")
        case "Antarctica": return qsTr("Antarctica")
        case "Arctic": return qsTr("Arctic")
        case "Asia": return qsTr("Asia")
        case "Atlantic": return qsTr("Atlantic")
        case "Australia": return qsTr("Australia")
        case "Europe": return qsTr("Europe")
        case "Indian": return qsTr("Indian Ocean")
        case "Pacific": return qsTr("Pacific")
        case "Etc": return qsTr("Other")
        default: return ""
        }
    }

    Menu {
        id: zoneMenu
        objectName: "timeZoneRegions"
        y: picker.height
        cascade: true
        height: Math.min(implicitHeight, picker.menuHeight)

        MenuItem {
            text: "UTC"
            checkable: true
            checked: picker.zone === "UTC"
            onTriggered: picker.zoneSelected("UTC")
        }

        Instantiator {
            model: picker.regions.filter(region => picker.regionLabel(region.Region) !== "")
            onObjectAdded: (index, menu) => zoneMenu.insertMenu(index + 1, menu)
            onObjectRemoved: (index, menu) => zoneMenu.removeMenu(menu)

            delegate: Menu {
                id: regionMenu
                required property var modelData
                objectName: "timeZoneRegion-" + modelData.Region
                title: picker.regionLabel(modelData.Region)
                width: 250
                height: Math.min(implicitHeight, picker.menuHeight)

                Instantiator {
                    model: regionMenu.modelData.Zones
                    onObjectAdded: (index, item) => regionMenu.insertItem(index, item)
                    onObjectRemoved: (index, item) => regionMenu.removeItem(item)

                    delegate: MenuItem {
                        required property string modelData
                        text: modelData.substring(modelData.indexOf("/") + 1).replace(/_/g, " ").replace(/\//g, " / ")
                        checkable: true
                        checked: picker.zone === modelData
                        onTriggered: picker.zoneSelected(modelData)
                    }
                }
            }
        }
    }
}
