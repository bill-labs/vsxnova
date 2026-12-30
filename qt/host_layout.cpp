#include "host_layout.h"

#include <QGuiApplication>
#include <QInputMethod>
#include <QLocale>
#include <QSocketNotifier>

#if defined(Q_OS_LINUX)
#include <X11/XKBlib.h>
#include <xkbcommon/xkbcommon.h>
#endif

HostLayout::HostLayout(QObject *parent) : QObject(parent)
{
#if defined(Q_OS_LINUX)
    if (QGuiApplication::platformName() == QStringLiteral("xcb")) {
        m_display = XOpenDisplay(nullptr);
        if (m_display) {
            int opcode, error;
            int major = XkbMajorVersion, minor = XkbMinorVersion;
            const unsigned events = XkbStateNotifyMask | XkbMapNotifyMask | XkbNewKeyboardNotifyMask;
            if (XkbQueryExtension(m_display, &opcode, &m_xkbEvent, &error, &major, &minor) &&
                XkbSelectEvents(m_display, XkbUseCoreKbd, events, events)) {
                m_socket = new QSocketNotifier(ConnectionNumber(m_display), QSocketNotifier::Read, this);
                connect(m_socket, &QSocketNotifier::activated, this, [this] {
                    bool changed = false;
                    while (XPending(m_display)) {
                        XkbEvent event{};
                        XNextEvent(m_display, &event.core);
                        if (event.type != m_xkbEvent)
                            continue;
                        if (event.any.xkb_type == XkbMapNotify)
                            XkbRefreshKeyboardMapping(&event.map);
                        changed |= event.any.xkb_type != XkbStateNotify ||
                            (event.state.changed & XkbGroupStateMask);
                    }
                    if (changed)
                        readXkb();
                });
                readXkb();
                return;
            }
            XCloseDisplay(m_display);
            m_display = nullptr;
        }
    }
#endif
    // Qt may expose only the input method locale, or only individual keys.
    const auto updateLocale = [this] {
        const auto locale = QGuiApplication::inputMethod()->locale();
        if (locale.script() == QLocale::CyrillicScript)
            setAlphabet(2);
        else if (locale.script() == QLocale::LatinScript)
            setAlphabet(1);
        else
            setAlphabet(0);
    };
    connect(QGuiApplication::inputMethod(), &QInputMethod::localeChanged, this, updateLocale);
    updateLocale();
}

HostLayout::~HostLayout()
{
#if defined(Q_OS_LINUX)
    if (m_display) {
        m_socket->setEnabled(false);
        XCloseDisplay(m_display);
    }
#endif
}

void HostLayout::setAlphabet(int alphabet)
{
    if (alphabet == m_alphabet)
        return;
    m_alphabet = alphabet;
    emit alphabetChanged(alphabet);
}

void HostLayout::readXkb()
{
#if defined(Q_OS_LINUX)
    XkbStateRec state{};
    if (XkbGetState(m_display, XkbUseCoreKbd, &state) != Success) {
        setAlphabet(0);
        return;
    }
    int first, last;
    XDisplayKeycodes(m_display, &first, &last);
    int latin = 0, cyrillic = 0;
    for (int code = first; code <= last; ++code) {
        const auto symbol = XkbKeycodeToKeysym(m_display, code, state.group, 0);
        const auto character = xkb_keysym_to_utf32(symbol);
        if ((character >= 'A' && character <= 'Z') || (character >= 'a' && character <= 'z'))
            ++latin;
        else if (character >= 0x0400 && character <= 0x052f)
            ++cyrillic;
    }
    setAlphabet(latin == cyrillic ? 0 : latin > cyrillic ? 1 : 2);
#endif
}
