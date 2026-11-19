import type {ReactNode} from 'react';
import {Squares2X2Icon, FolderIcon, KeyIcon, LanguageIcon, ArrowRightStartOnRectangleIcon} from '@heroicons/react/24/outline';
import {AppShell} from '@astryxdesign/core/AppShell';
import {TopNav, TopNavHeading, TopNavItem} from '@astryxdesign/core/TopNav';
import {Tooltip} from '@astryxdesign/core/Tooltip';
import {DropdownMenu} from '@astryxdesign/core/DropdownMenu';
import {Avatar} from '@astryxdesign/core/Avatar';
import {Icon} from '@astryxdesign/core/Icon';
import {useAuth} from '../lib/auth';
import {navigate, useLocation} from '../lib/router';
import {t, toggleLanguage} from '../lib/i18n';
import {Logo} from './Logo';

const NAV = [
  {href: '/app', label: () => t.browse, icon: Squares2X2Icon},
  {href: '/app/mine', label: () => t.mine, icon: FolderIcon},
  {href: '/app/agents', label: () => t.agents, icon: KeyIcon},
];

export function Shell({children}: {children: ReactNode}) {
  const {user, signOut} = useAuth();
  const {path} = useLocation();
  const current = (href: string) => (href === '/app' ? path === '/app' || path.startsWith('/app/h/') : path.startsWith(href));
  return (
    <AppShell
      mobileNav={false}

      topNav={
        <TopNav
          label="Axpace"
          heading={<TopNavHeading heading="Axpace" headingHref="/app" logo={<Logo size={22} />} />}
          startContent={NAV.map(item => (
            <Tooltip key={item.href} content={item.label()}>
              <TopNavItem label={item.label()} href={item.href} isIconOnly icon={<Icon icon={item.icon} />} isSelected={current(item.href)} />
            </Tooltip>
          ))}
          endContent={
            <DropdownMenu
              alignment="end"
              items={[
                {type: 'section', title: user?.email ?? user?.display_name, items: [{label: t.language, icon: <Icon icon={LanguageIcon} />, onClick: toggleLanguage}]},
                {type: 'divider'},
                {
                  label: t.signOut,
                  icon: <Icon icon={ArrowRightStartOnRectangleIcon} />,
                  onClick: () => {
                    void signOut().then(() => navigate('/', true));
                  },
                },
              ]}
              renderTrigger={props => <Avatar {...props} name={user?.display_name ?? ''} size="sm" tooltip={user?.display_name ?? t.account} />}
            />
          }
        />
      }>
      {children}
    </AppShell>
  );
}
