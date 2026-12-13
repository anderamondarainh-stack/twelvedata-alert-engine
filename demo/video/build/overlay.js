// Video-only overlay injected by record.py. It never touches the product's DOM state:
// it adds a cursor, click ripples, highlight rings and title cards on top of the page.
(() => {
  if (window.__v) return;
  const root = document.createElement('div');
  root.id = '__vroot';
  root.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483647;';
  document.documentElement.appendChild(root);

  const css = document.createElement('style');
  css.textContent = `
  #__vcur{position:absolute;left:0;top:0;width:34px;height:34px;will-change:transform;filter:drop-shadow(0 3px 6px rgba(0,0,0,.55));}
  #__vcur svg{width:100%;height:100%;transform-origin:4px 3px;transition:transform .12s cubic-bezier(.3,0,.2,1)}
  .__rip{position:absolute;width:16px;height:16px;margin:-8px 0 0 -8px;border-radius:50%;border:2px solid rgba(255,255,255,.9);
    background:rgba(198,255,0,.22);animation:__rip .55s cubic-bezier(.16,1,.3,1) forwards}
  @keyframes __rip{from{transform:scale(.4);opacity:1}to{transform:scale(3.2);opacity:0}}
  .__hl{position:absolute;border-radius:12px;border:3px solid #c6ff00;box-shadow:0 0 0 6px rgba(198,255,0,.16),0 0 38px rgba(198,255,0,.45);
    opacity:0;transform:scale(1.06);transition:opacity .35s ease,transform .5s cubic-bezier(.16,1,.3,1)}
  .__hl.on{opacity:1;transform:scale(1)}
  .__hl .__tag{position:absolute;left:-3px;top:-36px;background:#c6ff00;color:#0a0a0a;font:700 15px/1 ui-monospace,Menlo,Consolas,monospace;
    padding:8px 11px;border-radius:7px;letter-spacing:.04em;white-space:nowrap}
  .__card{position:absolute;inset:0;background:radial-gradient(1200px 700px at 50% 45%,#141a07 0%,#070707 60%,#000 100%);display:flex;flex-direction:column;
    justify-content:center;padding:0 0 0 220px;opacity:0;transition:opacity .7s ease;font-family:ui-monospace,Menlo,Consolas,monospace;color:#f3f3f3}
  .__card.on{opacity:1}
  .__card .k{color:#c6ff00;font-size:22px;letter-spacing:.32em;font-weight:700;margin-bottom:34px}
  .__card .h{font-size:86px;font-weight:800;line-height:1.02;letter-spacing:-.02em;max-width:1500px}
  .__card .h b{color:#c6ff00;font-weight:800}
  .__card .s{font-size:30px;color:#b9b9b9;margin-top:34px;font-family:system-ui,Segoe UI,sans-serif;max-width:1400px;line-height:1.35}
  .__card .t{font-size:24px;color:#e8e8e8;margin-top:64px;font-family:system-ui,Segoe UI,sans-serif}
  .__card .t span{color:#888}
  .__card .ln{opacity:0;filter:blur(14px);transform:translateY(18px);transition:opacity .9s ease,filter .9s ease,transform 1.1s cubic-bezier(.16,1,.3,1)}
  .__card.on .ln{opacity:1;filter:none;transform:none}
  .__card .bar{position:absolute;left:220px;bottom:150px;height:4px;width:0;background:#c6ff00;transition:width 2.6s cubic-bezier(.16,1,.3,1)}
  .__card.on .bar{width:420px}
  `;
  document.head.appendChild(css);

  const cur = document.createElement('div');
  cur.id = '__vcur';
  cur.innerHTML = '<svg viewBox="0 0 24 24"><path d="M4 2.5 L4 20.2 L8.6 16.1 L11.6 22.4 L14.6 21 L11.7 14.9 L18 14.6 Z" fill="#fff" stroke="#0b0b0b" stroke-width="1.4" stroke-linejoin="round"/></svg>';
  root.appendChild(cur);

  const st = { x: 1500, y: 980, anim: null, idle: true };
  const place = () => { cur.style.transform = `translate(${st.x - 4}px,${st.y - 3}px)`; };
  place();

  // Minimum-jerk easing: the velocity profile of a human reaching movement.
  const mj = t => t * t * t * (10 - 15 * t + 6 * t * t);
  const rectOf = sel => {
    const e = typeof sel === 'string' ? document.querySelector(sel) : sel;
    if (!e) return null;
    return e.getBoundingClientRect();
  };

  // Move along a gently curved path to an element (re-read every frame, so it lands
  // even if the element moves) or to a point. Resolves when it arrives.
  function moveTo(target, dur = 800, fx = 0.5, fy = 0.5) {
    if (st.anim) cancelAnimationFrame(st.anim);
    const x0 = st.x, y0 = st.y;
    const end = () => {
      if (Array.isArray(target)) return { x: target[0], y: target[1] };
      const r = rectOf(target); if (!r) return { x: x0, y: y0 };
      return { x: r.left + r.width * fx, y: r.top + r.height * fy };
    };
    const e0 = end();
    const dx = e0.x - x0, dy = e0.y - y0, d = Math.hypot(dx, dy) || 1;
    // control point offset perpendicular to the path: a wrist arc, not a ruler line
    const bend = Math.min(140, d * 0.18) * (dx > 0 ? 1 : -1);
    const nx = -dy / d, ny = dx / d;
    const t0 = performance.now();
    return new Promise(res => {
      const step = now => {
        const k = Math.min(1, (now - t0) / dur), u = mj(k);
        const e = end();
        const cx = (x0 + e.x) / 2 + nx * bend, cy = (y0 + e.y) / 2 + ny * bend;
        const a = (1 - u) * (1 - u), b = 2 * (1 - u) * u, c = u * u;
        st.x = a * x0 + b * cx + c * e.x; st.y = a * y0 + b * cy + c * e.y;
        place();
        if (k < 1) st.anim = requestAnimationFrame(step); else { st.anim = null; res([st.x, st.y]); }
      };
      st.anim = requestAnimationFrame(step);
    });
  }

  function press() {
    const svg = cur.querySelector('svg');
    svg.style.transform = 'scale(.82)';
    setTimeout(() => { svg.style.transform = ''; }, 140);
    const r = document.createElement('div');
    r.className = '__rip'; r.style.left = st.x + 'px'; r.style.top = st.y + 'px';
    root.appendChild(r); setTimeout(() => r.remove(), 700);
  }

  // Highlight ring that follows an element (feed items slide down as alerts arrive).
  const hls = {};
  function highlight(id, sel, tag, pad = 8, side) {
    unhighlight(id, true);
    const el = typeof sel === 'string' ? document.querySelector(sel) : sel;
    if (!el) return false;
    const h = document.createElement('div'); h.className = '__hl';
    if (tag) { const t = document.createElement('div'); t.className = '__tag'; t.textContent = tag; if (side === 'left') { t.style.left = 'auto'; t.style.right = 'calc(100% + 12px)'; t.style.top = '50%'; t.style.transform = 'translateY(-50%)'; } h.appendChild(t); }
    root.appendChild(h);
    const o = { h, el, raf: 0 };
    const track = () => {
      const r = el.getBoundingClientRect();
      h.style.left = (r.left - pad) + 'px'; h.style.top = (r.top - pad) + 'px';
      h.style.width = (r.width + 2 * pad) + 'px'; h.style.height = (r.height + 2 * pad) + 'px';
      o.raf = requestAnimationFrame(track);
    };
    track(); requestAnimationFrame(() => requestAnimationFrame(() => h.classList.add('on')));
    hls[id] = o; return true;
  }
  function unhighlight(id, now) {
    const o = hls[id]; if (!o) return; delete hls[id];
    o.h.classList.remove('on');
    setTimeout(() => { cancelAnimationFrame(o.raf); o.h.remove(); }, now ? 0 : 450);
  }

  function card(html) {
    const c = document.createElement('div'); c.className = '__card'; c.innerHTML = html + '<div class="bar"></div>';
    [...c.querySelectorAll('.ln')].forEach((l, i) => { l.style.transitionDelay = (0.25 + i * 0.32) + 's'; });
    root.appendChild(c); return c;
  }
  function cardIn(html, instant) {
    const c = card(html); c.id = '__card';
    if (instant) { c.style.transition = 'none'; c.classList.add('on'); }
    else requestAnimationFrame(() => requestAnimationFrame(() => c.classList.add('on')));
    return true;
  }
  function cardOut() {
    const c = document.getElementById('__card'); if (!c) return;
    c.style.transition = 'opacity .8s ease'; c.style.transitionDelay = '0s';
    [...c.querySelectorAll('.ln')].forEach(l => { l.style.transitionDelay = '0s'; });
    c.classList.remove('on'); setTimeout(() => c.remove(), 900);
  }
  function cardIn2(html) { cardOut(); return cardIn(html); }

  // Eased page scroll (the product's own smooth scroll is too quick and linear-ish).
  function scrollToY(y, dur = 1200) {
    const y0 = scrollY, t0 = performance.now();
    return new Promise(res => {
      const step = now => {
        const k = Math.min(1, (now - t0) / dur);
        scrollTo(0, y0 + (y - y0) * mj(k));
        if (k < 1) requestAnimationFrame(step); else res(scrollY);
      };
      requestAnimationFrame(step);
    });
  }

  // Idle hand: a tiny, slow drift so the cursor is never frozen while the voice talks.
  let tIdle = 0;
  (function drift() {
    tIdle += 1;
    if (!st.anim) {
      const k = tIdle / 60;
      cur.style.transform = `translate(${st.x - 4 + Math.sin(k * 0.9) * 2.2}px,${st.y - 3 + Math.sin(k * 0.7 + 1) * 1.6}px)`;
    }
    requestAnimationFrame(drift);
  })();

  window.__v = { moveTo, press, highlight, unhighlight, cardIn, cardOut, cardIn2, scrollToY, pos: () => [st.x, st.y], rectOf: s => { const r = rectOf(s); return r && [r.left, r.top, r.width, r.height]; } };
})();
