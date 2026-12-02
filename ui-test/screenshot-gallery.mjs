// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Shared HTML generation for screenshot galleries.
// Consumed by screenshot-reporter.ts (per-spec gallery) and merge-screenshots.mjs (combined gallery).
//
// @typedef {{
//   testTitle: string,
//   testFile: string,
//   imageSrc: string,
//   pageUrl: string,
//   diffSrc?: string,
//   expectedSrc?: string,
//   actualSrc?: string,
// }} GalleryEntry

export function escapeHtml(text) {
    const map = {
        '&': '&amp;',
        '<': '&lt;',
        '>': '&gt;',
        '"': '&quot;',
        "'": '&#039;',
    }
    return text.replace(/[&<>"']/g, (m) => map[m])
}

/**
 * @param {GalleryEntry[]} screenshots
 * @returns {string} full HTML document
 */
export function generateHTML(screenshots) {
    const fileSet = new Set(screenshots.map((s) => s.testFile))
    const hasDiffs = screenshots.some((s) => s.diffSrc)

    const items = screenshots
        .map(
            (s) => `
            <div class="screenshot-item">
                <div class="screenshot-header">
                    <span class="file-label">${escapeHtml(s.testFile)}</span>
                    <span class="test-title">${escapeHtml(s.testTitle)}</span>
                    ${s.pageUrl ? `<span class="page-url">${escapeHtml(s.pageUrl)}</span>` : ''}
                    <span class="diff-badge${s.diffSrc ? '' : ' diff-badge-placeholder'}">DIFF</span>
                </div>
                <button
                    type="button"
                    class="image-button"
                    aria-label="Open full size image: ${escapeHtml(s.testTitle)}"
                >
                    <img
                        src="${s.actualSrc || s.imageSrc}"
                        data-actual-src="${s.actualSrc || s.imageSrc}"
                        ${s.diffSrc ? `data-diff-src="${s.diffSrc}"` : ''}
                        ${s.expectedSrc ? `data-expected-src="${s.expectedSrc}"` : ''}
                        alt="${escapeHtml(s.testTitle)}"
                        loading="lazy"
                    />
                </button>
            </div>`
        )
        .join('')

    return `<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>Screenshot Gallery - Playwright Test Report</title>
    <style>
        * { margin: 0; padding: 0; box-sizing: border-box; }

        body {
            font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Oxygen-Sans, Ubuntu, Cantarell, "Helvetica Neue", sans-serif;
            background: #f0f0f0;
            color: #333;
        }

        .page-header {
            background: #2e7d32;
            color: white;
            padding: 0.5rem 0.75rem;
            box-shadow: 0 1px 3px rgba(0,0,0,0.15);
        }
        .page-header h1 { font-size: 1.125rem; font-weight: 500; }
        .page-header .subtitle { font-size: 0.8rem; opacity: 0.85; }

        .container { padding: 0.5rem; }

        .stats {
            font-size: 0.75rem;
            color: #888;
            margin-bottom: 0.5rem;
        }

        .screenshot-grid {
            display: grid;
            grid-template-columns: repeat(auto-fill, minmax(300px, 1fr));
            gap: 0.625rem;
            align-items: start;
        }

        .screenshot-item {
            background: white;
            border: 1px solid #d4d4d4;
            border-radius: 6px;
            overflow: hidden;
            box-shadow: 0 1px 3px rgba(0,0,0,0.08);
            transition: box-shadow 0.15s;
        }

        .screenshot-item:hover {
            box-shadow: 0 4px 12px rgba(0,0,0,0.15);
        }

        .screenshot-header {
            background: #fafafa;
            padding: 0.35rem 0.5rem;
            border-bottom: 1px solid #e8e8e8;
            display: flex;
            flex-direction: column;
            gap: 0.1rem;
        }

        .file-label {
            font-size: 0.625rem;
            font-family: 'Monaco', 'Menlo', 'Ubuntu Mono', monospace;
            color: #999;
            white-space: nowrap;
            overflow: hidden;
            text-overflow: ellipsis;
        }

        .test-title {
            font-size: 0.75rem;
            font-weight: 600;
            color: #222;
            white-space: nowrap;
            overflow: hidden;
            text-overflow: ellipsis;
        }

        .page-url {
            font-size: 0.625rem;
            font-family: 'Monaco', 'Menlo', 'Ubuntu Mono', monospace;
            color: #bbb;
            white-space: nowrap;
            overflow: hidden;
            text-overflow: ellipsis;
        }

        .image-button {
            display: block;
            width: 100%;
            aspect-ratio: 1;
            overflow: hidden;
            border: 0;
            padding: 0;
            background: #eee;
            cursor: zoom-in;
        }

        .image-button img {
            width: 100%;
            height: 100%;
            object-fit: cover;
            object-position: top center;
            display: block;
            transition: opacity 0.15s;
        }

        .image-button:hover img { opacity: 0.82; }

        .lightbox {
            position: fixed;
            inset: 0;
            display: none;
            align-items: center;
            justify-content: center;
            background: rgba(0,0,0,0.92);
            z-index: 9999;
            padding: 1rem;
            gap: 1rem;
        }
        .lightbox.open { display: flex; }

        .lightbox-content {
            max-width: min(90vw, calc(100vw - 8rem));
            max-height: 95vh;
            position: relative;
            display: flex;
            flex-direction: column;
            align-items: center;
            gap: 0.5rem;
        }

        .lightbox img {
            max-width: min(90vw, calc(100vw - 8rem));
            max-height: 88vh;
            object-fit: contain;
            box-shadow: 0 10px 30px rgba(0,0,0,0.4);
            border-radius: 4px;
            background: #111;
        }

        .lightbox-caption {
            color: #f0f0f0;
            font-size: 0.875rem;
            text-align: center;
            max-width: 90vw;
            word-break: break-word;
        }

        .lightbox-close {
            position: absolute;
            top: -0.5rem;
            right: -0.5rem;
            width: 2rem;
            height: 2rem;
            border: 0;
            border-radius: 9999px;
            background: rgba(255,255,255,0.85);
            color: #222;
            font-size: 1.25rem;
            line-height: 1;
            cursor: pointer;
        }

        .lightbox-nav {
            flex-shrink: 0;
            width: 2.5rem;
            height: 2.5rem;
            border: 0;
            border-radius: 9999px;
            background: rgba(255,255,255,0.85);
            color: #222;
            font-size: 1.25rem;
            line-height: 1;
            cursor: pointer;
            display: flex;
            align-items: center;
            justify-content: center;
            transition: opacity 0.15s;
        }
        .lightbox-nav:hover { background: #fff; }

        .lightbox-counter {
            color: #999;
            font-size: 0.75rem;
        }

        .view-toggle {
            display: inline-flex;
            gap: 0;
            margin-left: 1rem;
            border-radius: 4px;
            overflow: hidden;
            border: 1px solid rgba(255,255,255,0.3);
            vertical-align: middle;
        }
        .view-toggle label {
            font-size: 0.75rem;
            padding: 0.2rem 0.6rem;
            cursor: pointer;
            background: transparent;
            color: rgba(255,255,255,0.7);
            transition: background 0.15s, color 0.15s;
            user-select: none;
        }
        .view-toggle label:not(:last-child) {
            border-right: 1px solid rgba(255,255,255,0.2);
        }
        .view-toggle input { display: none; }
        .view-toggle input:checked + label {
            background: rgba(255,255,255,0.2);
            color: white;
            font-weight: 600;
        }

        .diff-badge {
            display: inline-block;
            align-self: flex-start;
            font-size: 0.55rem;
            font-weight: 700;
            letter-spacing: 0.05em;
            padding: 0.1rem 0.35rem;
            border-radius: 3px;
            background: #d32f2f;
            color: white;
            vertical-align: middle;
        }
        .diff-badge-placeholder { visibility: hidden; }

        .lightbox-view-toggle {
            display: inline-flex;
            gap: 0;
            border-radius: 4px;
            overflow: hidden;
            border: 1px solid rgba(255,255,255,0.3);
        }
        .lightbox-view-toggle label {
            font-size: 0.75rem;
            padding: 0.25rem 0.75rem;
            cursor: pointer;
            background: transparent;
            color: rgba(255,255,255,0.6);
            transition: background 0.15s, color 0.15s;
            user-select: none;
        }
        .lightbox-view-toggle label:not(:last-child) {
            border-right: 1px solid rgba(255,255,255,0.2);
        }
        .lightbox-view-toggle input { display: none; }
        .lightbox-view-toggle input:checked + label {
            background: rgba(255,255,255,0.15);
            color: white;
            font-weight: 600;
        }
        .lightbox-view-toggle .lb-toggle-diff + label { color: rgba(255,100,100,0.8); }
        .lightbox-view-toggle .lb-toggle-diff:checked + label { color: #ff6b6b; }
        .lightbox-view-toggle .lb-toggle-expected + label { color: rgba(100,200,255,0.8); }
        .lightbox-view-toggle .lb-toggle-expected:checked + label { color: #64c8ff; }

        .toggle-label { display: inline-flex; align-items: center; gap: 0.35rem; }
        .kbd {
            font-size: 0.6rem;
            font-family: inherit;
            padding: 0.05rem 0.3rem;
            border-radius: 3px;
            background: rgba(255,255,255,0.15);
            opacity: 0.6;
        }
        .toggle-tooltip {
            position: fixed;
            inset: unset;
            margin: 0;
            padding: 0.3rem 0.55rem;
            background: #222;
            color: #eee;
            font-size: 0.7rem;
            font-weight: 400;
            border: 0;
            border-radius: 4px;
            white-space: nowrap;
            box-shadow: 0 2px 8px rgba(0,0,0,0.3);
        }
        .toggle-tooltip::backdrop { display: none; }
        .toggle-tooltip::after {
            content: '';
            position: absolute;
            bottom: 100%;
            left: 50%;
            transform: translateX(-50%);
            border: 4px solid transparent;
            border-bottom-color: #222;
        }
    </style>
</head>
<body>
    <div class="page-header">
        <h1>Screenshot Gallery${
            hasDiffs
                ? `
            <span class="view-toggle" id="global-view-toggle">
                <input type="radio" name="global-view" value="actual" id="gv-actual" checked>
                <label for="gv-actual" class="has-tooltip"><span class="toggle-label">Actual<span class="kbd">1</span></span></label>
                <div class="toggle-tooltip" popover>Keyboard shortcut: 1</div>
                <input type="radio" name="global-view" value="diff" id="gv-diff">
                <label for="gv-diff" class="has-tooltip"><span class="toggle-label">Diff<span class="kbd">2</span></span></label>
                <div class="toggle-tooltip" popover>Keyboard shortcut: 2</div>
                <input type="radio" name="global-view" value="expected" id="gv-expected">
                <label for="gv-expected" class="has-tooltip"><span class="toggle-label">Expected<span class="kbd">3</span></span></label>
                <div class="toggle-tooltip" popover>Keyboard shortcut: 3</div>
            </span>`
                : ''
        }
        </h1>
        <div class="subtitle">Playwright Test Report &mdash; ${screenshots.length} screenshots &middot; ${fileSet.size} spec files</div>
    </div>

    <div class="container">
        <div class="stats">${screenshots.length} screenshots &middot; ${fileSet.size} spec files &middot; click any image to enlarge</div>
        <div class="screenshot-grid">
            ${items}
        </div>
    </div>

    <div id="lightbox" class="lightbox" aria-modal="true" role="dialog" aria-label="Full size screenshot preview">
        <button id="lightbox-prev" class="lightbox-nav lightbox-prev" type="button" aria-label="Previous screenshot">&#8249;</button>
        <div class="lightbox-content">
            <button id="lightbox-close" class="lightbox-close" type="button" aria-label="Close preview">&times;</button>
            <img id="lightbox-image" src="" alt="">
            <div id="lightbox-caption" class="lightbox-caption"></div>
            <div id="lightbox-controls" style="display:flex;align-items:center;gap:0.75rem;">
                <span id="lightbox-view-toggle" class="lightbox-view-toggle" style="display:none;">
                    <input type="radio" name="lb-view" value="actual" id="lb-actual" class="lb-toggle-actual" checked>
                    <label for="lb-actual" class="has-tooltip"><span class="toggle-label">Actual<span class="kbd">1</span></span></label>
                    <div class="toggle-tooltip" popover>Keyboard shortcut: 1</div>
                    <input type="radio" name="lb-view" value="diff" id="lb-diff" class="lb-toggle-diff">
                    <label for="lb-diff" class="has-tooltip"><span class="toggle-label">Diff<span class="kbd">2</span></span></label>
                    <div class="toggle-tooltip" popover>Keyboard shortcut: 2</div>
                    <input type="radio" name="lb-view" value="expected" id="lb-expected" class="lb-toggle-expected">
                    <label for="lb-expected" class="has-tooltip"><span class="toggle-label">Expected<span class="kbd">3</span></span></label>
                    <div class="toggle-tooltip" popover>Keyboard shortcut: 3</div>
                </span>
                <span id="lightbox-counter" class="lightbox-counter"></span>
            </div>
        </div>
        <button id="lightbox-next" class="lightbox-nav lightbox-next" type="button" aria-label="Next screenshot">&#8250;</button>
    </div>

    <script>
        (() => {
            const lightbox = document.getElementById('lightbox')
            const lightboxImage = document.getElementById('lightbox-image')
            const lightboxCaption = document.getElementById('lightbox-caption')
            const lightboxCounter = document.getElementById('lightbox-counter')
            const lightboxViewToggle = document.getElementById('lightbox-view-toggle')
            const closeButton = document.getElementById('lightbox-close')
            const prevButton = document.getElementById('lightbox-prev')
            const nextButton = document.getElementById('lightbox-next')
            const imageButtons = Array.from(document.querySelectorAll('.image-button'))
            const globalToggle = document.getElementById('global-view-toggle')

            if (!lightbox || !lightboxImage || !lightboxCaption || !closeButton || !prevButton || !nextButton || !lightboxCounter) {
                return
            }

            let currentIndex = -1
            let viewMode = 'actual'
            const preloadCache = new Map()

            function getSrcForMode(img, mode) {
                if (mode === 'diff' && img.dataset.diffSrc) return img.dataset.diffSrc
                if (mode === 'expected' && img.dataset.expectedSrc) return img.dataset.expectedSrc
                return img.dataset.actualSrc || img.src
            }

            function setViewMode(mode) {
                viewMode = mode
                const globalRadio = globalToggle?.querySelector('input[value="' + mode + '"]')
                if (globalRadio) globalRadio.checked = true
                const lbRadio = lightboxViewToggle?.querySelector('input[value="' + mode + '"]')
                if (lbRadio) lbRadio.checked = true
                imageButtons.forEach(function(button) {
                    const img = button.querySelector('img')
                    if (!img) return
                    img.src = getSrcForMode(img, mode)
                })
                if (currentIndex >= 0) {
                    const img = imageButtons[currentIndex]?.querySelector('img')
                    if (img) lightboxImage.src = getSrcForMode(img, mode)
                }
            }

            if (globalToggle) {
                globalToggle.querySelectorAll('input[name="global-view"]').forEach(function(radio) {
                    radio.addEventListener('change', function() { setViewMode(this.value) })
                })
            }

            if (lightboxViewToggle) {
                lightboxViewToggle.querySelectorAll('input[name="lb-view"]').forEach(function(radio) {
                    radio.addEventListener('change', function() { setViewMode(this.value) })
                })
            }

            function preloadNearby(index) {
                const start = Math.max(0, index - 4)
                const end = Math.min(imageButtons.length - 1, index + 4)
                for (let i = start; i <= end; i++) {
                    if (i === index) continue
                    const src = imageButtons[i]?.querySelector('img')?.getAttribute('data-actual-src')
                    if (src && !preloadCache.has(src)) {
                        const img = new Image()
                        img.src = src
                        preloadCache.set(src, img)
                    }
                }
            }

            function showScreenshot(index) {
                const img = imageButtons[index]?.querySelector('img')
                if (!img) return
                currentIndex = index
                lightboxImage.src = getSrcForMode(img, viewMode)
                lightboxImage.alt = img.alt
                lightboxCaption.textContent = img.alt || ''
                lightboxCounter.textContent = (index + 1) + ' / ' + imageButtons.length

                if (lightboxViewToggle) {
                    lightboxViewToggle.style.display = img.dataset.diffSrc ? '' : 'none'
                }

                const radio = lightboxViewToggle?.querySelector('input[value="' + viewMode + '"]')
                if (radio) radio.checked = true

                preloadNearby(index)
            }

            function openLightbox(index) {
                showScreenshot(index)
                lightbox.classList.add('open')
            }

            function closeLightbox() {
                lightbox.classList.remove('open')
                currentIndex = -1
                lightboxImage.src = ''
                lightboxImage.alt = ''
                lightboxCaption.textContent = ''
            }

            function prevScreenshot() {
                showScreenshot(currentIndex > 0 ? currentIndex - 1 : imageButtons.length - 1)
            }

            function nextScreenshot() {
                showScreenshot(currentIndex < imageButtons.length - 1 ? currentIndex + 1 : 0)
            }

            imageButtons.forEach(function(button, i) {
                button.addEventListener('click', function() { openLightbox(i) })
            })

            prevButton.addEventListener('click', prevScreenshot)
            nextButton.addEventListener('click', nextScreenshot)
            closeButton.addEventListener('click', closeLightbox)

            lightbox.addEventListener('click', function(event) {
                if (event.target === lightbox) closeLightbox()
            })

            document.querySelectorAll('.has-tooltip').forEach(function(label) {
                const popover = label.nextElementSibling
                if (!popover || !popover.hasAttribute('popover')) return
                let hideTimer
                label.addEventListener('mouseenter', function() {
                    clearTimeout(hideTimer)
                    popover.showPopover()
                    const rect = label.getBoundingClientRect()
                    popover.style.left = (rect.left + rect.width / 2 - popover.offsetWidth / 2) + 'px'
                    popover.style.top = (rect.bottom + 8) + 'px'
                })
                label.addEventListener('mouseleave', function() {
                    hideTimer = setTimeout(function() { popover.hidePopover() }, 80)
                })
            })

            document.addEventListener('keydown', function(event) {
                if (event.key === '1') setViewMode('actual')
                if (event.key === '2') setViewMode('diff')
                if (event.key === '3') setViewMode('expected')
                if (!lightbox.classList.contains('open')) return
                if (event.key === 'Escape') closeLightbox()
                if (event.key === 'ArrowLeft') prevScreenshot()
                if (event.key === 'ArrowRight') nextScreenshot()
            })
        })()
    </script>
</body>
</html>`
}
