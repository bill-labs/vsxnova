#pragma once

#include <QImage>
#include <QPainter>
#include <QQuickWindow>
#include <QSGImageNode>
#include <QSGRenderNode>
#include <QSGTexture>
#include <atomic>
#include <memory>

#if QT_VERSION >= QT_VERSION_CHECK(6, 6, 0)
#include <rhi/qrhi.h>
#else
#include <QtGui/private/qrhi_p.h>
#endif

// The render thread accounts for video updates once Qt queues them to present.
// The GUI thread samples the totals for the toolbar.
class GuestPresentation
{
public:
    void submit(quint64 update) { m_submitted = update; }

    void present()
    {
        if (m_submitted <= m_presented)
            return;
        if (m_presented) {
            m_missed.fetch_add(m_submitted - m_presented - 1, std::memory_order_relaxed);
        }
        m_presented = m_submitted;
    }

    quint64 missed() const { return m_missed.load(std::memory_order_relaxed); }

private:
    quint64 m_submitted = 0, m_presented = 0;
    std::atomic<quint64> m_missed{0};
};

class GuestFrameTexture final : public QSGTexture
{
public:
    explicit GuestFrameTexture(QRhiTexture *texture) : m_texture(texture) {}
    qint64 comparisonKey() const override { return qint64(quintptr(m_texture.get())); }
    QRhiTexture *rhiTexture() const override { return m_texture.get(); }
    QSize textureSize() const override { return m_texture->pixelSize(); }
    bool hasAlphaChannel() const override { return true; }
    bool hasMipmaps() const override { return false; }

    void submit(const QImage &frame, QRect damage)
    {
        m_frame = frame;
        m_damage = m_damage.united(damage);
    }

    void commitTextureOperations(QRhi *, QRhiResourceUpdateBatch *batch) override
    {
        if (m_damage.isEmpty())
            return;
        if (m_damage == m_frame.rect()) {
            batch->uploadTexture(m_texture.get(), m_frame);
        } else {
            QRhiTextureSubresourceUploadDescription upload(m_frame);
            upload.setSourceTopLeft(m_damage.topLeft());
            upload.setSourceSize(m_damage.size());
            upload.setDestinationTopLeft(m_damage.topLeft());
            batch->uploadTexture(m_texture.get(), QRhiTextureUploadDescription({0, 0, upload}));
        }
        m_damage = {};
        m_frame = {};
    }

private:
    const std::unique_ptr<QRhiTexture> m_texture;
    QImage m_frame;
    QRect m_damage;
};

class GuestSoftwareFrame final : public QSGRenderNode
{
public:
    explicit GuestSoftwareFrame(QQuickWindow *window) : m_window(window) {}
    RenderingFlags flags() const override { return BoundedRectRendering; }
    QRectF rect() const override { return m_rect; }

    void sync(const QImage &frame, QRectF rect, bool changed)
    {
        if (changed)
            m_frame = frame;
        if (changed || rect != m_rect) {
            m_rect = rect;
            markDirty(DirtyGeometry | DirtyMaterial);
        }
    }

    void render(const RenderState *state) override
    {
        auto *painter = static_cast<QPainter *>(
            m_window->rendererInterface()->getResource(m_window, QSGRendererInterface::PainterResource));
        if (!painter)
            return;
        painter->setWorldTransform({});
        if (const auto *clip = state->clipRegion())
            painter->setClipRegion(*clip, Qt::IntersectClip);
        painter->setWorldTransform(matrix()->toTransform());
        painter->setOpacity(inheritedOpacity());
        painter->setRenderHint(QPainter::SmoothPixmapTransform);
        painter->drawImage(m_rect, m_frame);
    }

private:
    QQuickWindow *const m_window;
    QImage m_frame;
    QRectF m_rect;
};

inline QSGNode *syncGuestVideo(QQuickWindow *window, QSGNode *previous,
                              const QImage &frame, QRect damage, QRectF rect, bool &submitted)
{
    if (frame.isNull()) {
        delete previous;
        return nullptr;
    }
    const auto *renderer = window->rendererInterface();
    if (renderer->graphicsApi() == QSGRendererInterface::Software) {
        auto *node = previous ? static_cast<GuestSoftwareFrame *>(previous) : new GuestSoftwareFrame(window);
        submitted = !previous || !damage.isEmpty();
        node->sync(frame, rect, submitted);
        return node;
    }

    auto *node = static_cast<QSGImageNode *>(previous);
    if (node && damage.isEmpty()) {
        node->setRect(rect);
        return node;
    }
    std::unique_ptr<QSGImageNode> created;
    if (!node) {
        created.reset(window->createImageNode());
        if (!created)
            return nullptr;
        node = created.get();
        node->setOwnsTexture(true);
        node->setFiltering(QSGTexture::Linear);
    }
    if (auto *rhi = static_cast<QRhi *>(renderer->getResource(window, QSGRendererInterface::RhiResource))) {
        auto *texture = dynamic_cast<GuestFrameTexture *>(node->texture());
        if (!texture || texture->textureSize() != frame.size()) {
            auto resource = std::unique_ptr<QRhiTexture>(rhi->newTexture(QRhiTexture::RGBA8, frame.size()));
            if (!resource->create())
                return previous;
            texture = new GuestFrameTexture(resource.release());
            node->setTexture(texture);
            damage = frame.rect();
        }
        texture->submit(frame, damage);
        node->markDirty(QSGNode::DirtyMaterial);
    } else {
        auto *texture = window->createTextureFromImage(frame);
        if (!texture)
            return previous;
        node->setTexture(texture);
    }
    node->setSourceRect(QRectF(frame.rect()));
    node->setRect(rect);
    created.release();
    submitted = true;
    return node;
}
