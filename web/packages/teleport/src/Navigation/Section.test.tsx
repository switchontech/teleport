import { render, screen } from 'design/utils/testing';

import { resolveSourceOfferURL, SectionFooter } from './Section';

test('source offer uses the injected immutable revision and falls back locally', () => {
  const revision = 'a'.repeat(40);

  expect(resolveSourceOfferURL('__TELEPORT_SOURCE_OFFER_URL__')).toBe(
    'https://github.com/switchontech/teleport'
  );
  expect(
    resolveSourceOfferURL(
      `https://github.com/switchontech/teleport/tree/${revision}`
    )
  ).toBe(`https://github.com/switchontech/teleport/tree/${revision}`);
});

test('AGPL footer visibly links to the deployed fork source', () => {
  render(<SectionFooter edition="oss" showPoweredByLogo={false} />);

  expect(
    screen.getByRole('link', { name: 'Source code' })
  ).toHaveAttribute(
    'href',
    'https://github.com/switchontech/teleport'
  );
});
