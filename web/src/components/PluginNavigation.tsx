import { Button } from "@heroui/react";
import { ChevronDown, Puzzle, Settings2 } from "lucide-react";
import { useState } from "react";
import { useI18n } from "../i18n";
import { usePlugins, installedPackage, catalogPackage } from "../plugins";
import { pluginName } from "../pluginApi";

const inactiveClass = "text-[var(--sidebar-muted)] hover:bg-[var(--sidebar-hover)] hover:text-white";

function submenuProps(current: boolean) {
 return {
  variant: current ? "secondary" : "ghost",
  className: current ? "justify-start gap-2" : `justify-start gap-2 font-medium ${inactiveClass}`,
  "aria-current": current ? "page" : undefined,
 } as const;
}

export default function PluginNavigation({ active, collapsed, titlebarInset, expandSidebar }: { active: boolean; collapsed: boolean; titlebarInset?: boolean; expandSidebar: () => void }) {
 const {catalog,selected,open}=usePlugins();const {locale,t}=useI18n();const zh=locale.startsWith("zh");
 const [expanded, setExpanded] = useState(false);
 const collapsedPad=titlebarInset?"pl-[22px] pr-0":"pl-4 pr-0";
 const activeClass = active ? "bg-[var(--sidebar-active)] text-white" : inactiveClass;
 return <div className="dark flex flex-col gap-0.5">
  <button aria-label={t("nav.plugins")} aria-current={active?"page":undefined} aria-expanded={!collapsed&&expanded} className={`flex h-10 shrink-0 cursor-pointer items-center rounded-[12px] text-left text-[13px] font-medium transition-[padding,background-color,color] duration-[320ms] ease-[cubic-bezier(0.22,1,0.36,1)] ${collapsed?collapsedPad:"px-3"} ${activeClass}`} title={collapsed?t("nav.plugins"):undefined} type="button" onClick={()=>{if(collapsed){expandSidebar();setExpanded(true);}else setExpanded(value=>!value);}}>
   <Puzzle className="size-4 shrink-0" strokeWidth={1.8} />
   <span className="sidebar-label ml-3">{t("nav.plugins")}</span>
   {!collapsed&&<ChevronDown className={`ml-auto size-4 transition-transform ${expanded?"rotate-180":""}`} />}
  </button>
  {!collapsed&&expanded&&<div className="flex flex-col gap-1 pt-1 pl-4">
    <Button size="sm" {...submenuProps(active && !selected)} onPress={()=>open()}><Settings2 className="size-3.5" />{zh?"管理插件":"Manage plugins"}</Button>
    {catalog?.deployments.filter(d=>!d.removed).map(d=>{
     const manifest=(installedPackage(catalog,d.id)||catalogPackage(catalog,d.id))?.manifest;
     return <Button key={d.id} size="sm" {...submenuProps(active && selected === d.id)} onPress={()=>open(d.id)}><Puzzle className="size-3.5" /><span className="truncate">{pluginName(manifest,locale,d.id)}</span></Button>;
    })}
   </div>}
 </div>;
}
