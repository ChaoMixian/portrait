import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { errorMessage } from "./api";
import { plugins, type Catalog, type PluginPackage, type PluginView } from "./pluginApi";

type PluginContext = { catalog: Catalog | null; error: string; selected: string; refresh: () => Promise<void>; open: (id?: string) => void };
const Context = createContext<PluginContext | null>(null);
const selectedFromURL = () => location.pathname === "/plugins" ? new URLSearchParams(location.search).get("plugin") || "" : "";
export function PluginProvider({ children }: { children: ReactNode }) {
 const [catalog,setCatalog] = useState<Catalog | null>(null);
 const [error,setError] = useState("");
 const [selected,setSelected] = useState(selectedFromURL);
 const alive = useRef(true);
 const refresh = useCallback(async () => { const value = await plugins.catalog(); if (alive.current) { setCatalog(value); setError(""); } },[]);
 useEffect(() => {
  alive.current = true; const controller=new AbortController(); let timer=0;
  const tick=async()=>{try{const value=await plugins.catalog(controller.signal);if(!controller.signal.aborted){setCatalog(value);setError("");}}catch(e){if(!controller.signal.aborted)setError(errorMessage(e));}finally{if(!controller.signal.aborted)timer=window.setTimeout(tick,3000);}};
  void tick(); return()=>{alive.current=false;controller.abort();clearTimeout(timer);};
 },[]);
 useEffect(()=>{const change=()=>setSelected(selectedFromURL());window.addEventListener("popstate",change);return()=>window.removeEventListener("popstate",change);},[]);
 const open=useCallback((id="")=>{history.pushState(null,"","/plugins"+(id?"?plugin="+encodeURIComponent(id):""));window.dispatchEvent(new PopStateEvent("popstate"));},[]);
 return <Context.Provider value={{catalog,error,selected,refresh,open}}>{children}</Context.Provider>;
}
export function usePlugins(){const value=useContext(Context);if(!value)throw new Error("PluginProvider required");return value;}
export function usePluginResources(){
 const [view,setView]=useState<PluginView|null>(null);const [error,setError]=useState("");
 useEffect(()=>{const controller=new AbortController();let timer=0;const tick=async()=>{try{const value=await plugins.resources(controller.signal);if(!controller.signal.aborted){setView(value);setError("");}}catch(e){if(!controller.signal.aborted)setError(errorMessage(e));}finally{if(!controller.signal.aborted)timer=window.setTimeout(tick,3000);}};void tick();return()=>{controller.abort();clearTimeout(timer);};},[]);
 return {view,error};
}
export function installedPackage(catalog: Catalog|null,id:string){const d=catalog?.deployments.find(d=>d.id===id&&!d.removed);return catalog?.packages.find(p=>p.digest===d?.digest);}
export function isBuiltinPlugin(catalog:Catalog|null,id:string){return !!catalog?.builtins.some(p=>p.manifest.id===id);}
export function catalogPackage(catalog: Catalog|null,id:string):PluginPackage|undefined{
 const bundled=catalog?.builtins.find(p=>p.manifest.id===id);
 if(bundled)return bundled;
 return catalog?.packages.filter(p=>p.manifest.id===id).sort((a,b)=>b.manifest.build-a.manifest.build||a.digest.localeCompare(b.digest))[0];
}
export function updatePackage(catalog:Catalog|null,id:string):PluginPackage|undefined{
 const deployment=catalog?.deployments.find(d=>d.id===id&&!d.removed),current=installedPackage(catalog,id),candidate=catalog?.builtins.find(p=>p.manifest.id===id);
 if(!deployment||!candidate)return;
 if(!current)return candidate;
 return candidate.manifest.build>current.manifest.build?candidate:undefined;
}
