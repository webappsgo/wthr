'use strict';

function localizedDecimal(value, locale) { return new Intl.NumberFormat(locale || 'en', { minimumFractionDigits: 1, maximumFractionDigits: 1 }).format(value); }

function projectMapPoint(latitude, longitude, zoom) {
    const scale = 256 * Math.pow(2, zoom);
    const latitudeRadians = Math.max(-85.05112878, Math.min(85.05112878, latitude)) * Math.PI / 180;
    return {
      x: (longitude + 180) / 360 * scale,
      y: (1 - Math.asinh(Math.tan(latitudeRadians)) / Math.PI) / 2 * scale
    };
  }

function unprojectMapPoint(x, y, zoom) {
    const scale = 256 * Math.pow(2, zoom);
    const n = Math.PI - 2 * Math.PI * y / scale;
    return {
      latitude: Math.atan(Math.sinh(n)) * 180 / Math.PI,
      longitude: x / scale * 360 - 180
    };
  }

function createEarthquakeMap(element, options) {
    const svgNS = 'http://www.w3.org/2000/svg';
    let width = Math.max(element.clientWidth, 320);
    let height = Math.max(element.clientHeight, 240);
    const svg = document.createElementNS(svgNS, 'svg');
    svg.classList.add('earthquake-map-surface');
    svg.setAttribute('viewBox', `0 0 ${width} ${height}`);
    svg.setAttribute('role', 'group');
    svg.setAttribute('aria-label', element.dataset.mapLabel);
    svg.setAttribute('preserveAspectRatio', 'none');
    element.replaceChildren(svg);
    element.classList.add('earthquake-map-enhanced');

    const controls = document.createElement('div');
    controls.className = 'earthquake-map-controls';
    const zoomIn = document.createElement('button');
    zoomIn.type = 'button';
    zoomIn.className = 'btn btn-secondary earthquake-map-control';
    zoomIn.textContent = '+';
    zoomIn.setAttribute('aria-label', element.dataset.zoomInLabel);
    const zoomOut = document.createElement('button');
    zoomOut.type = 'button';
    zoomOut.className = 'btn btn-secondary earthquake-map-control';
    zoomOut.textContent = '−';
    zoomOut.setAttribute('aria-label', element.dataset.zoomOutLabel);
    controls.append(zoomIn, zoomOut); element.appendChild(controls);

    const attribution = document.createElement('a');
    attribution.className = 'earthquake-map-attribution';
    attribution.href = 'https://www.openstreetmap.org/copyright';
    attribution.target = '_blank';
    attribution.rel = 'noopener noreferrer';
    attribution.textContent = '© OpenStreetMap contributors';
    element.appendChild(attribution);

    const center = projectMapPoint(options.latitude, options.longitude, options.zoom);
    let zoom = options.zoom;
    let centerX = center.x;
    let centerY = center.y;
    function draw() {
      const left = centerX - width / 2;
      const top = centerY - height / 2;
      svg.replaceChildren();
      svg.setAttribute('viewBox', `${left} ${top} ${width} ${height}`);

      const firstTileX = Math.floor(left / 256);
      const lastTileX = Math.floor((left + width) / 256);
      const firstTileY = Math.max(0, Math.floor(top / 256));
      const lastTileY = Math.min(Math.pow(2, zoom) - 1, Math.floor((top + height) / 256));
      for (let tileY = firstTileY; tileY <= lastTileY; tileY++) {
        for (let tileX = firstTileX; tileX <= lastTileX; tileX++) {
          const wrappedX = ((tileX % Math.pow(2, zoom)) + Math.pow(2, zoom)) % Math.pow(2, zoom);
          const tile = document.createElementNS(svgNS, 'image');
          tile.setAttribute('x', String(tileX * 256));
          tile.setAttribute('y', String(tileY * 256));
          tile.setAttribute('width', '256');
          tile.setAttribute('height', '256');
          tile.setAttribute('href', `https://tile.openstreetmap.org/${zoom}/${wrappedX}/${tileY}.png`);
          tile.setAttribute('aria-hidden', 'true');
          tile.addEventListener('error', function() {
            if (!element.querySelector('.earthquake-map-error')) {
              const error = document.createElement('p');
              error.className = 'earthquake-map-error';
              error.setAttribute('role', 'status');
              error.textContent = element.dataset.errorText;
              element.appendChild(error);
            }
          }, { once: true });
          svg.appendChild(tile);
        }
      }

      options.markers.forEach(function(marker) {
        const point = projectMapPoint(marker.latitude, marker.longitude, zoom);
        const group = document.createElementNS(svgNS, 'g');
        group.classList.add('earthquake-map-marker');
        group.setAttribute('tabindex', '0');
        group.setAttribute('role', 'button');
        group.setAttribute('aria-label', marker.label);
        const circle = document.createElementNS(svgNS, 'circle');
        const severityClass = marker.magnitude < 2 ? 'earthquake-map-marker-minor'
          : marker.magnitude < 5 ? 'earthquake-map-marker-moderate'
          : marker.magnitude < 6 ? 'earthquake-map-marker-strong'
          : 'earthquake-map-marker-major';
        circle.classList.add(severityClass);
        circle.setAttribute('cx', String(point.x));
        circle.setAttribute('cy', String(point.y));
        circle.setAttribute('r', String(Math.max(6, marker.magnitude * 2.5)));
        circle.setAttribute('aria-hidden', 'true');
        const hitTarget = document.createElementNS(svgNS, 'circle');
        hitTarget.classList.add('earthquake-map-marker-hit');
        hitTarget.setAttribute('cx', String(point.x));
        hitTarget.setAttribute('cy', String(point.y));
        hitTarget.setAttribute('r', '22');
        hitTarget.setAttribute('aria-hidden', 'true');
        group.append(circle, hitTarget);
        group.addEventListener('click', function() { showEarthquakeMapDialog(marker, element, group); });
        group.addEventListener('keydown', function(event) {
          if (event.key === 'Enter' || event.key === ' ') {
            event.preventDefault();
            showEarthquakeMapDialog(marker, element, group);
          }
        });
        svg.appendChild(group);
      });
    }

    function setView(latitude, longitude, nextZoom) {
      zoom = Math.max(2, Math.min(18, nextZoom));
      const point = projectMapPoint(latitude, longitude, zoom);
      centerX = point.x;
      centerY = point.y;
      draw();
    }

    zoomIn.addEventListener('click', function() {
      const point = unprojectMapPoint(centerX, centerY, zoom);
      setView(point.latitude, point.longitude, zoom + 1);
    });
    zoomOut.addEventListener('click', function() {
      const point = unprojectMapPoint(centerX, centerY, zoom);
      setView(point.latitude, point.longitude, zoom - 1);
    });

    let drag = null;
    svg.addEventListener('pointerdown', function(event) {
      if (event.target.closest('.earthquake-map-marker')) return;
      drag = { x: event.clientX, y: event.clientY, centerX: centerX, centerY: centerY };
      svg.setPointerCapture(event.pointerId);
    });
    svg.addEventListener('pointermove', function(event) {
      if (!drag) return;
      const scaleX = width / svg.getBoundingClientRect().width;
      const scaleY = height / svg.getBoundingClientRect().height;
      centerX = drag.centerX - (event.clientX - drag.x) * scaleX;
      centerY = drag.centerY - (event.clientY - drag.y) * scaleY;
      svg.setAttribute('viewBox', `${centerX - width / 2} ${centerY - height / 2} ${width} ${height}`);
    });
    svg.addEventListener('pointerup', function() {
      if (!drag) return;
      drag = null;
      draw();
    });
    svg.addEventListener('pointercancel', function() {
      if (!drag) return;
      drag = null;
      draw();
    });
    svg.addEventListener('wheel', function(event) {
      event.preventDefault();
      const point = unprojectMapPoint(centerX, centerY, zoom);
      setView(point.latitude, point.longitude, zoom + (event.deltaY < 0 ? 1 : -1));
    }, { passive: false });

    if ('ResizeObserver' in window) {
      new ResizeObserver(function() {
        width = Math.max(element.clientWidth, 320);
        height = Math.max(element.clientHeight, 240);
        draw();
      }).observe(element);
    } else {
      window.addEventListener('resize', function() {
        width = Math.max(element.clientWidth, 320);
        height = Math.max(element.clientHeight, 240);
        draw();
      }, { passive: true });
    }

    draw();
    return { setView: setView };
  }

function showEarthquakeMapDialog(marker, mapElement, opener) {
    const dialog = document.createElement('dialog');
    dialog.className = 'map-popup-dialog';
    const popup = document.createElement('section');
    popup.className = 'map-popup stack';
    const title = document.createElement('h2');
    title.className = 'map-popup-title';
    title.id = 'map-popup-title';
    title.textContent = 'M ' + localizedDecimal(marker.magnitude, mapElement.dataset.locale);
    dialog.setAttribute('aria-labelledby', title.id);
    const place = document.createElement('p');
    place.className = 'map-popup-place';
    place.textContent = marker.place;
    const time = document.createElement('p');
    time.className = 'map-popup-time';
    time.textContent = marker.time;
    const depth = document.createElement('p');
    depth.className = 'map-popup-meta';
    depth.textContent = mapElement.dataset.depthLabel + ': ' + localizedDecimal(marker.depth, mapElement.dataset.locale) + ' ' + mapElement.dataset.kmLabel;
    popup.append(title, place, time, depth);
    if (marker.tsunami) {
      const warning = document.createElement('p');
      warning.className = 'map-popup-warning';
      warning.textContent = mapElement.dataset.tsunamiLabel;
      popup.appendChild(warning);
    }
    let detailURL = null;
    try {
      const parsedURL = new URL(marker.url, window.location.href);
      if (parsedURL.protocol === 'https:' && parsedURL.hostname === 'earthquake.usgs.gov') {
        detailURL = parsedURL.href;
      }
    } catch (_) {
      detailURL = null;
    }
    if (detailURL) {
      const link = document.createElement('a');
      link.href = detailURL;
      link.target = '_blank';
      link.rel = 'noopener noreferrer';
      link.className = 'map-popup-link';
      link.textContent = mapElement.dataset.detailLabel;
      popup.appendChild(link);
    }
    const close = document.createElement('button');
    close.type = 'button';
    close.className = 'btn btn-secondary';
    close.textContent = mapElement.dataset.closeLabel;
    close.addEventListener('click', function() { dialog.close(); }); popup.appendChild(close);
    dialog.appendChild(popup);
    dialog.addEventListener('click', function(event) {
      if (event.target === dialog) dialog.close();
    });
    dialog.addEventListener('close', function() {
      dialog.remove();
      if (opener && opener.isConnected) opener.focus();
    });
    document.body.appendChild(dialog); dialog.showModal();
  }


function initializeEarthquakeMap() {
  const element = document.getElementById('map');
  if (!element) return;
  let mapOptions;
  if (element.dataset.latitude !== undefined) {
    const latitude = Number(element.dataset.latitude);
    const longitude = Number(element.dataset.longitude);
    const magnitude = Number(element.dataset.magnitude);
    mapOptions = {
      latitude: latitude,
      longitude: longitude,
      zoom: 8,
      markers: [{
        latitude: latitude,
        longitude: longitude,
        magnitude: magnitude,
        place: element.dataset.place || '',
        time: element.dataset.time || '',
        depth: Number(element.dataset.depth) || 0,
        tsunami: element.dataset.tsunami === '1',
        label: 'M ' + localizedDecimal(magnitude, element.dataset.locale) + ', ' + (element.dataset.place || '')
      }]
    };
  } else {
    const data = (function () {
      const payload = element.dataset.earthquakeMap;
      if (!payload) return null;
      try { return JSON.parse(payload); } catch (_error) { return null; }
    })();
    if (!data || !Array.isArray(data.earthquakes)) return;
    mapOptions = {
      latitude: Number(data.centerLat),
      longitude: Number(data.centerLon),
      zoom: data.hasLocation ? 6 : 2,
      markers: data.earthquakes.map(function (earthquake) {
        const magnitude = Number(earthquake.mag);
        return {
          latitude: Number(earthquake.lat),
          longitude: Number(earthquake.lng),
          magnitude: magnitude,
          place: earthquake.place || '',
          time: earthquake.time || '',
          depth: Number(earthquake.depth) || 0,
          tsunami: Boolean(earthquake.tsunami),
          url: earthquake.url || '',
          label: 'M ' + localizedDecimal(magnitude, element.dataset.locale) + ', ' + (earthquake.place || '')
        };
      })
    };
  }
  const map = createEarthquakeMap(element, mapOptions);
  document.addEventListener('click', function (event) {
    const focus = event.target.closest('[data-js-action="earthquake-focus-map"]');
    if (!focus || !map) return;
    map.setView(Number(focus.dataset.lat), Number(focus.dataset.lng), 8);
  });
}

if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', initializeEarthquakeMap, { once: true });
} else {
  initializeEarthquakeMap();
}
