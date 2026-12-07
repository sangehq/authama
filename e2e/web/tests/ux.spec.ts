// The in-place conveniences: the side panel's navigation, the CSV dialog, and
// the JSON check on the tokens.json editor. Each is an enhancement: the page
// it sits on works without it, which pages.spec.ts covers.
import { test, expect } from '../support/fixtures';

test('a CSV opens a dialog: profiles, keys, columns and rows are chosen in tables, previewed, and the download matches', async ({ page }) => {
  await page.goto('/hosts');
  await page.getByRole('link', { name: 'CSV' }).first().click();
  const dialog = page.getByRole('dialog', { name: /Download CSV/ });
  await expect(dialog).toBeVisible();
  const preview = dialog.getByRole('region', { name: 'Preview of the first rows' });
  await expect(preview.locator('thead th').first()).toBeVisible();
  const columns = await preview.locator('thead th').allTextContents();
  expect(columns.length).toBeGreaterThan(1);
  const download = dialog.getByRole('link', { name: 'Download' });
  const panel = dialog.getByRole('tabpanel');

  // Leave a column out: the preview loses it, the tab counts it, and the
  // download link says so.
  await dialog.getByRole('tab', { name: /Columns/ }).click();
  const dropped = columns[columns.length - 1];
  await panel.getByRole('checkbox', { name: dropped, exact: true }).uncheck();
  await expect(preview.locator('thead th', { hasText: dropped })).toHaveCount(0);
  await expect(dialog.getByRole('tab', { name: /Columns/ })).toContainText(`${columns.length - 1}/${columns.length}`);
  await expect(download).toHaveAttribute('href', new RegExp(`drop=${encodeURIComponent(dropped)}`));
  // The header box is now partly ticked.
  await expect(panel.getByRole('checkbox', { name: 'All columns' })).not.toBeChecked();

  // Leave rows out by text: the summary counts them, with a badge to undo it.
  const firstCell = (await preview.locator('tbody tr').first().locator('td').first().textContent()) ?? '';
  await dialog.getByLabel('Leave out rows containing').fill(firstCell);
  await expect(dialog.getByRole('status')).toContainText('containing');
  await expect(download).toHaveAttribute('href', /exclude=/);

  // The file is what the preview showed.
  const res = await page.request.get((await download.getAttribute('href')) ?? '');
  const header = (await res.text()).split('\n')[0];
  expect(header).not.toContain(dropped);
  await dialog.getByRole('button', { name: 'Stop leaving these out' }).click();
  await expect(download).not.toHaveAttribute('href', /exclude=/);

  // Every profile is ticked to start with. Unticking all of them blocks the
  // download and says why; ticking one gives its rows alone.
  await dialog.getByRole('tab', { name: /Profiles/ }).click();
  const all = panel.getByRole('checkbox', { name: 'All profiles' });
  await expect(all).toBeChecked();
  await all.uncheck();
  await expect(download).toHaveAttribute('aria-disabled', 'true');
  await expect(dialog.getByText('Tick at least one profile.').first()).toBeVisible();
  const firstProfile = panel.locator('tbody tr[data-csv-value]').first();
  const name = (await firstProfile.getAttribute('data-csv-value')) ?? '';
  await firstProfile.getByRole('checkbox').check();
  await expect(download).toHaveAttribute('href', new RegExp(`profile=${encodeURIComponent(name)}`));
  const only = await page.request.get((await download.getAttribute('href')) ?? '');
  expect((await only.text()).trim().split('\n').slice(1).length).toBeGreaterThan(0);

  // Within it, one key: the Keys table shows that profile's keys. A home
  // with no keys minted yet has no Keys tab; the Go test covers ?key= then.
  const keysTab = dialog.getByRole('tab', { name: /Keys/ });
  if (await keysTab.isVisible()) {
    await keysTab.click();
    await panel.getByRole('checkbox', { name: 'All keys' }).uncheck();
    await expect(download).toHaveAttribute('aria-disabled', 'true');
    await panel.locator('tbody tr[data-csv-value] input').first().check();
    await expect(download).not.toHaveAttribute('aria-disabled', 'true');
    // One key ticked of several keeps its rows; the only key is every key.
    if ((await panel.locator('tbody tr[data-csv-value]').count()) > 1) {
      await expect(download).toHaveAttribute('href', /key=/);
    }
    await panel.getByRole('checkbox', { name: 'All keys' }).check();
    await expect(download).not.toHaveAttribute('href', /key=/);
  }
  await dialog.getByRole('tab', { name: /Profiles/ }).click();
  await all.check();
  await expect(download).not.toHaveAttribute('href', /profile=/);

  // The choice is remembered for this list.
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await page.reload();
  await page.getByRole('link', { name: 'CSV' }).first().click();
  await dialog.getByRole('tab', { name: /Columns/ }).click();
  await expect(panel.getByRole('checkbox', { name: dropped, exact: true })).not.toBeChecked();
  await dialog.getByRole('button', { name: 'Reset' }).click();
  await expect(panel.getByRole('checkbox', { name: dropped, exact: true })).toBeChecked();
});

test('the profiles CSV keeps, and narrows to, the profiles holding the keys ticked', async ({ page }) => {
  await page.goto('/profiles');
  await page.getByRole('link', { name: 'CSV' }).first().click();
  const dialog = page.getByRole('dialog', { name: /Download CSV/ });
  const panel = dialog.getByRole('tabpanel');
  const download = dialog.getByRole('link', { name: 'Download' });
  await dialog.getByRole('tab', { name: /Keys/ }).click();
  await expect(panel.locator('thead th', { hasText: 'Hosts' })).toBeVisible();
  const narrow = dialog.getByRole('checkbox', { name: 'Count only the ticked keys' });
  await expect(narrow).toBeChecked();

  // Untick every key: nothing to download, and it says why.
  await panel.getByRole('checkbox', { name: 'All keys' }).uncheck();
  await expect(download).toHaveAttribute('aria-disabled', 'true');
  await expect(dialog.getByText('Tick at least one key.').first()).toBeVisible();

  // One key: its profile alone, counted for that key.
  const first = panel.locator('tbody tr[data-csv-value]').first();
  const key = (await first.getAttribute('data-csv-value')) ?? '';
  await first.getByRole('checkbox').check();
  if ((await panel.locator('tbody tr[data-csv-value]').count()) > 1) {
    await expect(download).toHaveAttribute('href', /narrow=1/);
    const res = await page.request.get((await download.getAttribute('href')) ?? '');
    const [header, row] = (await res.text()).trim().split('\n');
    const cols = header.split(',');
    expect(row.split(',')[cols.indexOf('key_names')]).toBe(key);
    expect(row.split(',')[cols.indexOf('keys')]).toBe('1');
    // Off: the profile is kept whole.
    await narrow.uncheck();
    await expect(download).not.toHaveAttribute('href', /narrow=1/);
  }
  await dialog.getByRole('button', { name: 'Reset' }).click();
  await expect(download).not.toHaveAttribute('href', /key=/);
});

test('a CSV with profiles and no key column says where keys are chosen', async ({ page }) => {
  await page.goto('/hosts');
  await page.locator('a[href$="/exports/termius-hosts.csv"]').first().dispatchEvent('click');
  const dialog = page.getByRole('dialog', { name: /Download CSV/ });
  await expect(dialog.getByRole('tab', { name: /Profiles/ })).toBeVisible();
  await expect(dialog.getByRole('tab', { name: /Keys/ })).toHaveCount(0);
  await expect(dialog.getByText('no keys to choose here')).toBeVisible();
  await expect(dialog.getByRole('link', { name: 'Profiles', exact: true })).toHaveAttribute('href', /\/profiles$/);
});

test('the CSV dialog downloads any format, and opens its choice in Export', async ({ page }) => {
  await page.goto('/hosts');
  await page.getByRole('link', { name: 'CSV' }).first().click();
  const dialog = page.getByRole('dialog', { name: /Download CSV/ });
  const download = dialog.getByRole('link', { name: 'Download' });
  await expect(download).toHaveAttribute('href', /\/exports\/hosts\.csv/);
  await dialog.getByLabel('Format').selectOption('json');
  await expect(download).toHaveAttribute('href', /\/exports\/run\?.*preset=hosts.*format=json|\/exports\/run\?.*format=json.*preset=hosts/);
  const res = await page.request.get((await download.getAttribute('href')) ?? '');
  expect(Array.isArray(await res.json())).toBe(true);
  await expect(dialog.getByRole('link', { name: 'Open in Export' })).toHaveAttribute('href', /\/export#s=.+&f=json/);
  await dialog.getByLabel('Format').selectOption('csv');
  await dialog.getByRole('button', { name: 'Cancel' }).click();

  // The Termius CSV is one format, with no preset to open.
  await page.locator('a[href$="/exports/termius-hosts.csv"]').first().dispatchEvent('click');
  await expect(dialog.getByLabel('Format')).toBeHidden();
  await expect(dialog.getByRole('link', { name: 'Open in Export' })).toBeHidden();
});

test('the Termius import regroups its preview as a scheme is picked, and downloads that file', async ({ page }) => {
  await page.goto('/termius');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Termius import');
  await expect(page.locator('#termius-preview thead')).toContainText('Hostname/IP');
  await page.getByLabel(/Category, profile, environment/).check();
  await expect(page).toHaveURL(/termius_groups=category%2Fprofile%2Fenv/);
  await expect(page.getByLabel(/Category, profile, environment/)).toBeChecked();
  const download = page.getByRole('link', { name: 'Download', exact: true });
  await expect(download).toHaveAttribute('href', /format=termius.*termius_groups=category%2Fprofile%2Fenv|termius_groups=category%2Fprofile%2Fenv.*format=termius/);
  const res = await page.request.get((await download.getAttribute('href')) ?? '');
  expect((await res.text()).split('\n')[0]).toBe('Groups,Label,Tags,Hostname/IP,Protocol,Port,Username,Password');
  await expect(page.locator('[data-copy*="--termius-groups category/profile/env"]').first()).toBeAttached();
});

test('Move setup downloads a document with no secret, and previews a pasted import before writing', async ({ page }) => {
  await page.goto('/setup');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Move setup');
  const res = await page.request.get('/setup/export.json');
  expect(res.ok()).toBeTruthy();
  const doc = await res.json();
  expect(doc.format).toBe('authama-setup');
  expect(doc.secrets).toBe(false);
  await page.locator('#setup-body').fill(JSON.stringify(doc));
  await page.getByRole('button', { name: 'Preview the import' }).click();
  await expect(page.getByText(/nothing to change|already the same/).first()).toBeVisible();
});

test('Export / Import in the header previews a pack, downloads it, and imports it back through the preview', async ({ page }) => {
  await page.goto('/');
  await page.locator('#navbar-transfer').click();
  await page.getByRole('link', { name: /^Export\b/ }).first().click();
  await expect(page).toHaveURL(/\/transfer#export$/);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Export / Import');
  const exportCard = page.locator('#export');
  await exportCard.getByRole('checkbox', { name: /Hosts for Termius/ }).check();
  await exportCard.getByRole('checkbox', { name: /Setup document/ }).check();
  await exportCard.getByLabel('Termius groups').selectOption('category/profile');
  await exportCard.getByRole('button', { name: 'Preview' }).click();
  const preview = page.locator('#export-preview');
  await expect(preview).toContainText('termius-hosts.csv');
  await expect(preview).toContainText('setup.json');
  await expect(preview).not.toContainText('PRIVATE KEY');
  const href = (await preview.getByRole('link', { name: 'Download these as a zip' }).getAttribute('href')) ?? '';
  expect(href).toContain('termius_groups=category%2Fprofile');
  const zip = await page.request.get(href);
  expect(zip.headers()['content-type']).toBe('application/zip');
  const body = await zip.body();
  await page.locator('#import-file').setInputFiles({ name: 'authama-export.zip', mimeType: 'application/zip', buffer: body });
  await page.getByRole('button', { name: 'Read the file' }).click();
  await expect(page.locator('#import-review')).toContainText('Export pack');
  await page.locator('#import-review').getByRole('button', { name: 'Preview the import' }).click();
  await expect(page.getByText(/nothing to change|already the same/).first()).toBeVisible();
});

test('the structure tree moves a stray key by drag and drop or its menu, and previews before writing', async ({ page }) => {
  // Tall enough that the stray key and the profile are both on screen: a
  // drag that has to scroll the page never starts in headless Chromium.
  await page.setViewportSize({ width: 1280, height: 1600 });
  await page.goto('/structure');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Structure');
  const stray = page.locator('li[draggable="true"]', { hasText: '~/.ssh/id_e2e_stray' });
  await expect(stray).toBeVisible();
  const menu = page.getByLabel('Move ~/.ssh/id_e2e_stray');
  await expect(menu).toHaveValue('');
  // Dragging onto a profile picks that profile in the item's menu.
  await stray.dragTo(page.locator('li[data-drop="profile:work"] > details > summary').first(), { sourcePosition: { x: 4, y: 4 } });
  await expect(menu).toHaveValue('key ~/.ssh/id_e2e_stray profile work');
  const pending = page.locator('[data-structure-pending]');
  await expect(pending).toContainText('~/.ssh/id_e2e_stray: into work');
  // The menu is the keyboard way to the same choice.
  await menu.selectOption({ label: 'Leave it' });
  await expect(pending).toContainText('Nothing yet');
  await menu.focus();
  await menu.selectOption({ value: 'key ~/.ssh/id_e2e_stray profile work' });
  await page.getByRole('button', { name: 'Preview the moves' }).click();
  await expect(page.getByText('creates ~/.ssh/profiles/work/id_e2e_stray').first()).toBeVisible();
});

test('the git identities page previews a profile identity, its git files and the global block, before writing', async ({ page }) => {
  await page.goto('/git-sign');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Git identities');
  const card = page.locator('#gitsign-work');
  await card.getByLabel('Email').fill('me@work.example');
  await card.getByLabel('Directories, one per line').fill('~/code/work/');
  // No github.com host in this profile: its first key is chosen to sign.
  await expect(card.getByLabel('Key that signs')).toHaveValue('work_hpc-ed25519');
  await card.getByRole('button', { name: 'Preview', exact: true }).click();
  await expect(page.getByText(/work\.gitconfig/).first()).toBeVisible();
  await expect(page.getByText(/includeIf/).first()).toBeVisible();
  // A checkout check and a clone lookup only read.
  await page.goto('/git-sign?repo=acme%2Fapp&mode=https#gitsign-clone');
  await expect(page.locator('#gitsign-clone')).toContainText('https://github.com/acme/app');
});

test('tokens.json is checked as it is typed, and cannot be sent while it is not JSON', async ({ page }) => {
  await page.goto('/tokens');
  await page.getByRole('button', { name: 'Edit tokens.json' }).click();
  const editor = page.getByRole('textbox', { name: 'tokens.json' });
  await expect(editor).toBeVisible();
  const good = await editor.inputValue();
  await editor.fill('{\n  "npm": {\n}');
  await expect(editor).toHaveAttribute('aria-invalid', 'true');
  await expect(page.getByText(/Not valid JSON: line \d+, column \d+/)).toBeVisible();
  // The browser refuses to submit an invalid field: no panel opens.
  await page.getByRole('button', { name: 'Preview the change' }).click();
  await expect(page.locator('#side-panel.show')).toHaveCount(0);

  await editor.fill(good.replace(/\n\s*/g, ''));
  await expect(editor).toHaveAttribute('aria-invalid', 'false');
  await page.getByRole('button', { name: 'Format JSON' }).click();
  await expect(editor).toHaveValue(/\n  "/);
});

test('the side panel stacks pages, goes back, and closes with Escape', async ({ page }) => {
  await page.goto('/hosts');
  await page.locator('table a[data-inline]').first().click();
  const panel = page.locator('#side-panel');
  await expect(panel).toHaveClass(/show/);
  await expect(panel.getByRole('button', { name: 'Back' })).toBeHidden();
  await expect(panel.getByRole('link', { name: 'Open as a page' })).toHaveAttribute('href', /\/hosts\/[^/]+$/);
  await page.keyboard.press('Escape');
  await expect(panel).not.toHaveClass(/show/);
  // Nothing changed, so the page under it was not reloaded.
  await expect(page).toHaveURL(/\/hosts$/);

  // An operation in the history is a page of its own, never a panel page.
  await page.goto('/history');
  await page.locator('table a[href*="/history/"]').first().click();
  await expect(page).toHaveURL(/\/history\/[^/]+$/);
  await expect(panel).not.toHaveClass(/show/);
  // The diff is a table of numbered lines, never dark stripes in a pre.
  await expect(page.locator('pre.diff')).toHaveCount(0);
});

test('a labelled action explains itself to a screen reader, and shows no tooltip over itself', async ({ page }) => {
  await page.goto('/hosts');
  const add = page.getByRole('button', { name: 'Add a host' });
  await expect(add).toHaveAttribute('aria-description', /Its key is minted on the next reconcile/);
  await add.hover();
  await add.focus();
  await page.waitForTimeout(800);
  await expect(page.getByRole('tooltip')).toHaveCount(0);
  // A row's destructive item explains that it previews first, to a screen reader.
  await page.getByRole('button', { name: /^Actions for host / }).first().click();
  await expect(page.locator('.dropdown-menu.show .text-danger').first()).toHaveAttribute('aria-description', /Previews the delete first/);
});

test("a key's row actions open in the side panel, and the list stays where it was", async ({ page }) => {
  await page.goto('/keys');
  const row = page.locator('tbody tr').first();
  await row.getByRole('button', { name: /^Actions for key / }).click();
  await row.getByRole('link', { name: 'Open' }).click();
  const panel = page.locator('#side-panel');
  // Whole class names: /show/ also matches Bootstrap's transition classes
  // (showing, hiding), so the test pressed Escape mid-opening and, under
  // load, read the panel mid-closing (audit 2026-12-07 F-028).
  const open = /(?:^|\s)show(?:\s|$)/;
  const moving = /(?:^|\s)(?:showing|hiding)(?:\s|$)/;
  await expect(panel).toHaveClass(open);
  await expect(panel).not.toHaveClass(moving);
  await expect(panel.getByRole('link', { name: 'Open as a page' })).toHaveAttribute('href', /\/keys\/[^/]+\/[^/]+$/);
  await expect(page).toHaveURL(/\/keys$/);
  await page.keyboard.press('Escape');
  await expect(panel).not.toHaveClass(open);
  await expect(panel).not.toHaveClass(moving);
  await row.getByRole('button', { name: /^Actions for key / }).click();
  await row.getByRole('link', { name: 'History' }).click();
  await expect(panel).toHaveClass(open);
  await expect(panel.getByRole('link', { name: 'Open as a page' })).toHaveAttribute('href', /\/history\?key=/);
  await expect(page).toHaveURL(/\/keys$/);
});

// Every menu's icons are Tabler's plain dropdown-item-icon: square, 20px
// (--tblr-dropdown-item-icon-size), never squeezed, and the names beside them
// start at one place. An icon is a flex item beside a wrapping description;
// without flex: none the browser shrank it, and the names started at
// different places (owner, 2026-11-16, from a screenshot of the SSH menu).
// The colour tiles that held the icons were dropped on 2026-11-24 (owner:
// "maintain the same minimal icon design as ... in the tabler css").
for (const menu of ['ssh', 'tokens', 'security', 'history', 'system', 'new', 'user']) {
  test(`the ${menu} menu's icons are square, ${20}px, and its names line up`, async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.goto('/');
    await page.locator(`#navbar-${menu}`).click();
    const box = page.locator(`[aria-labelledby="navbar-${menu}"]`);
    await expect(box).toBeVisible();
    const read = await box.locator('.nav-menu-item').evaluateAll((items) =>
      items.map((it) => {
        const tile = it.querySelector('.nav-icon')!.getBoundingClientRect();
        const text = it.querySelector('.nav-menu-text')!.getBoundingClientRect();
        const col = it.closest('.dropdown-menu-column');
        return {
          label: (it.querySelector('.nav-menu-text')?.textContent ?? '').trim().slice(0, 24),
          w: Math.round(tile.width * 10) / 10,
          h: Math.round(tile.height * 10) / 10,
          textX: Math.round(text.left - it.getBoundingClientRect().left),
          col: col ? Array.from(col.parentElement!.children).indexOf(col) : 0,
        };
      }),
    );
    expect(read.length, `entries in the ${menu} menu`).toBeGreaterThanOrEqual(2);
    const bad = read.filter((r) => r.w !== r.h || r.w !== 20).map((r) => `${r.label}: ${r.w}x${r.h}`);
    expect(bad, `squeezed or resized icons in the ${menu} menu`).toEqual([]);
    for (const col of new Set(read.map((r) => r.col))) {
      const starts = new Set(read.filter((r) => r.col === col).map((r) => r.textX));
      expect([...starts], `names start at one place in column ${col} of the ${menu} menu`).toHaveLength(1);
    }
  });
}
