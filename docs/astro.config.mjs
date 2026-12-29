import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import starlightOpenAPI, { openAPISidebarGroups } from 'starlight-openapi';

const repo = 'https://github.com/kadi1m/wg-m-core';

export default defineConfig({
  site: 'https://kadi1m.github.io',
  base: '/wg-m-core',
  integrations: [
    starlight({
      title: 'wg-m-core API',
      description: 'Manage the devices of a wg-m-core network from your own apps.',
      social: [{ icon: 'github', label: 'GitHub', href: repo }],
      editLink: { baseUrl: `${repo}/edit/main/docs/` },
      // One page per call, made from the same file that the Go tests check
      // against the code.
      plugins: [starlightOpenAPI([{ base: 'api', schema: './openapi.yaml', sidebar: { label: 'Reference', collapsed: false } }])],
      sidebar: [
        {
          label: 'Guide',
          items: [
            { label: 'Overview', link: '/' },
            'getting-started',
            'concepts',
            'keys',
            'errors',
          ],
        },
        ...openAPISidebarGroups,
      ],
    }),
  ],
});
