#pragma once

#include <QPoint>
#include <QPointer>

#include <functional>
#include <memory>

class QWindow;

class PointerCapture
{
public:
    using Motion = std::function<void(double, double)>;
    using Changed = std::function<void(bool)>;

    PointerCapture(Motion motion, Changed changed);
    ~PointerCapture();

    static bool supported();
    bool start(QWindow *window, const QPoint &anchor);
    void stop();
    void sample(const QPoint &anchor);
    bool active() const { return m_active; }
    bool pending() const;

private:
    class Wayland;

    void setActive(bool active);

    Motion m_motion;
    Changed m_changed;
    std::unique_ptr<Wayland> m_wayland;
    QPointer<QWindow> m_window;
    QPoint m_anchor;
    bool m_active = false;
};
