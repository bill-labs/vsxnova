.pragma library

function tint(surface, ink, strength) {
    return Qt.tint(surface, Qt.alpha(ink, strength))
}

function outline(surface, ink) {
    return tint(surface, ink, 0.36)
}

function divider(surface, ink) {
    return tint(surface, ink, 0.22)
}
