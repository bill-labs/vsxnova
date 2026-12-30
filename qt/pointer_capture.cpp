#include "pointer_capture.h"

#include <QCursor>
#include <QGuiApplication>
#include <QWindow>

#include <utility>

#if defined(Q_OS_LINUX)
#include <qpa/qplatformnativeinterface.h>
#include <wayland-client.h>

#include "pointer-constraints-client-protocol.h"
#include "relative-pointer-client-protocol.h"

#include <cstring>

class PointerCapture::Wayland
{
public:
    explicit Wayland(PointerCapture &capture) : m_capture(capture)
    {
        auto *application = qGuiApp->nativeInterface<QNativeInterface::QWaylandApplication>();
        m_display = application->display();
        m_registry = wl_display_get_registry(m_display);
        static const wl_registry_listener listener{global, globalRemoved};
        wl_registry_add_listener(m_registry, &listener, this);
        wl_display_flush(m_display);
    }

    ~Wayland()
    {
        stop();
        if (m_relativeManager)
            zwp_relative_pointer_manager_v1_destroy(m_relativeManager);
        if (m_constraints)
            zwp_pointer_constraints_v1_destroy(m_constraints);
        wl_registry_destroy(m_registry);
    }

    bool start(QWindow *window)
    {
        auto *application = qGuiApp->nativeInterface<QNativeInterface::QWaylandApplication>();
        auto *pointer = application->pointer();
        auto *native = QGuiApplication::platformNativeInterface();
        auto *surface = static_cast<wl_surface *>(native->nativeResourceForWindow("surface", window));
        if (!m_constraints || !m_relativeManager || !pointer || !surface)
            return false;

        static const zwp_relative_pointer_v1_listener relativeListener{motion};
        static const zwp_locked_pointer_v1_listener lockListener{locked, unlocked};
        m_relative = zwp_relative_pointer_manager_v1_get_relative_pointer(m_relativeManager, pointer);
        zwp_relative_pointer_v1_add_listener(m_relative, &relativeListener, this);
        m_lock = zwp_pointer_constraints_v1_lock_pointer(
            m_constraints, surface, pointer, nullptr, ZWP_POINTER_CONSTRAINTS_V1_LIFETIME_ONESHOT);
        zwp_locked_pointer_v1_add_listener(m_lock, &lockListener, this);
        wl_display_flush(m_display);
        return true;
    }

    void stop()
    {
        if (m_relative)
            zwp_relative_pointer_v1_destroy(std::exchange(m_relative, nullptr));
        if (m_lock)
            zwp_locked_pointer_v1_destroy(std::exchange(m_lock, nullptr));
        wl_display_flush(m_display);
    }

    bool pending() const { return m_lock != nullptr; }

private:
    static void global(void *data, wl_registry *registry, uint32_t name,
                       const char *interface, uint32_t)
    {
        auto &self = *static_cast<Wayland *>(data);
        if (!self.m_constraints && std::strcmp(interface, zwp_pointer_constraints_v1_interface.name) == 0) {
            self.m_constraints = static_cast<zwp_pointer_constraints_v1 *>(
                wl_registry_bind(registry, name, &zwp_pointer_constraints_v1_interface, 1));
        } else if (!self.m_relativeManager && std::strcmp(interface, zwp_relative_pointer_manager_v1_interface.name) == 0) {
            self.m_relativeManager = static_cast<zwp_relative_pointer_manager_v1 *>(
                wl_registry_bind(registry, name, &zwp_relative_pointer_manager_v1_interface, 1));
        }
    }

    static void globalRemoved(void *, wl_registry *, uint32_t) {}

    static void locked(void *data, zwp_locked_pointer_v1 *)
    {
        static_cast<Wayland *>(data)->m_capture.setActive(true);
    }

    static void unlocked(void *data, zwp_locked_pointer_v1 *)
    {
        auto &self = *static_cast<Wayland *>(data);
        self.stop();
        self.m_capture.setActive(false);
    }

    static void motion(void *data, zwp_relative_pointer_v1 *, uint32_t, uint32_t,
                       wl_fixed_t dx, wl_fixed_t dy, wl_fixed_t, wl_fixed_t)
    {
        auto &capture = static_cast<Wayland *>(data)->m_capture;
        if (capture.active())
            capture.m_motion(wl_fixed_to_double(dx), wl_fixed_to_double(dy));
    }

    PointerCapture &m_capture;
    wl_display *m_display = nullptr;
    wl_registry *m_registry = nullptr;
    zwp_pointer_constraints_v1 *m_constraints = nullptr;
    zwp_relative_pointer_manager_v1 *m_relativeManager = nullptr;
    zwp_locked_pointer_v1 *m_lock = nullptr;
    zwp_relative_pointer_v1 *m_relative = nullptr;
};
#else
class PointerCapture::Wayland
{
public:
    bool start(QWindow *) { return false; }
    bool pending() const { return false; }
    void stop() {}
};
#endif

PointerCapture::PointerCapture(Motion motion, Changed changed)
    : m_motion(std::move(motion)), m_changed(std::move(changed))
{
#if defined(Q_OS_LINUX)
    if (qGuiApp->nativeInterface<QNativeInterface::QWaylandApplication>())
        m_wayland = std::make_unique<Wayland>(*this);
#endif
}

PointerCapture::~PointerCapture()
{
    if (m_window)
        m_window->setMouseGrabEnabled(false);
}

bool PointerCapture::supported()
{
#if defined(Q_OS_LINUX)
    if (qGuiApp->nativeInterface<QNativeInterface::QWaylandApplication>())
        return true;
    return QGuiApplication::platformName() == "xcb";
#elif defined(Q_OS_WIN) || defined(Q_OS_MACOS)
    return true;
#else
    return false;
#endif
}

bool PointerCapture::start(QWindow *window, const QPoint &anchor)
{
    if (m_wayland)
        return m_wayland->start(window);
    if (!supported() || !window->setMouseGrabEnabled(true))
        return false;

    m_window = window;
    m_anchor = anchor;
    QCursor::setPos(anchor);
    setActive(true);
    return true;
}

bool PointerCapture::pending() const
{
    return m_wayland && m_wayland->pending();
}

void PointerCapture::stop()
{
    if (m_wayland)
        m_wayland->stop();
    if (m_window) {
        m_window->setMouseGrabEnabled(false);
        m_window.clear();
    }
    setActive(false);
}

void PointerCapture::sample(const QPoint &anchor)
{
    if (!m_window || !m_active)
        return;

    const QPoint delta = QCursor::pos() - m_anchor;
    if (anchor != m_anchor || !delta.isNull()) {
        m_anchor = anchor;
        QCursor::setPos(anchor);
        if (!delta.isNull())
            m_motion(delta.x(), delta.y());
    }
}

void PointerCapture::setActive(bool active)
{
    if (std::exchange(m_active, active) != active)
        m_changed(active);
}
