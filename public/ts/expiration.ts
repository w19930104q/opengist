// Live expiration controls and remaining-time labels.
//
// Server-rendered relative text remains useful without JavaScript and for
// screen readers/initial paint. This module refreshes the visible label once
// per second and wires the preset/custom date toggle on edit forms.

const relativeFormatters = new Map<string, Intl.RelativeTimeFormat>();

function relativeFormatter(locale: string): Intl.RelativeTimeFormat {
    const cached = relativeFormatters.get(locale);
    if (cached) return cached;

    const formatter = new Intl.RelativeTimeFormat(locale || "en-US", {
        numeric: "always",
    });
    relativeFormatters.set(locale, formatter);
    return formatter;
}

function formatRemaining(remainingMs: number, locale: string): string {
    const totalSeconds = Math.round(remainingMs / 1000);
    const units: ReadonlyArray<[Intl.RelativeTimeFormatUnit, number]> = [
        ["year", 31536000],
        ["month", 2592000],
        ["day", 86400],
        ["hour", 3600],
        ["minute", 60],
        ["second", 1],
    ];

    for (const [unit, secondsPerUnit] of units) {
        if (Math.abs(totalSeconds) >= secondsPerUnit || unit === "second") {
            const value = Math.trunc(totalSeconds / secondsPerUnit);
            return relativeFormatter(locale).format(value, unit);
        }
    }

    return relativeFormatter(locale).format(totalSeconds, "second");
}

function updateCountdown(element: HTMLElement): void {
    const expiresAt = Number(element.dataset.expiresAt);
    if (!Number.isFinite(expiresAt) || expiresAt <= 0) return;

    const label = element.querySelector<HTMLElement>("[data-expires-remaining]") ?? element;
    const remainingMs = expiresAt * 1000 - Date.now();

    if (remainingMs <= 0) {
        label.textContent = element.dataset.expiredLabel || "Expired";
        return;
    }

    label.textContent = formatRemaining(remainingMs, element.dataset.locale || "en-US");
}

function updateCountdowns(): void {
    document
        .querySelectorAll<HTMLElement>("[data-expires-at]")
        .forEach(updateCountdown);
}

function initExpirationControls(): void {
    document.querySelectorAll<HTMLSelectElement>("[data-expire-select]").forEach((select) => {
        if (select.dataset.expireControlReady === "1") return;
        select.dataset.expireControlReady = "1";

        const syncCustomInput = () => {
            const form = select.form;
            const customInput = form?.querySelector<HTMLInputElement>("[data-expire-at]");
            customInput?.classList.toggle("hidden", select.value !== "custom");
        };

        select.addEventListener("change", syncCustomInput);
        syncCustomInput();
    });

    updateCountdowns();
}

initExpirationControls();
window.setInterval(updateCountdowns, 1000);

// hx-boost swaps body content on navigations, so initialize controls and
// labels inserted by the new page after each swap/history restore.
document.body.addEventListener("htmx:afterSwap", initExpirationControls);
document.body.addEventListener("htmx:historyRestore", initExpirationControls);
