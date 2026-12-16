import { useEffect, useState } from "react";
export interface Resource { id:string; plugin:string; type:string; key:string; name:string; value:unknown; updatedAt:number; stale:boolean; }
export interface PluginNode { node:string; name:string; platform?:string; arch?:string; error?:string; resources:Resource[]; instances:{plugin:string;state:string;error?:string;rolledBack?:boolean}[]; }
export interface ResourceView { nodes:PluginNode[]; }
export interface PageContext { locale:string; theme:"light"|"dark"; }
interface PageBridge {
 ready:Promise<boolean>; context:PageContext;
 onContext(fn:(context:PageContext)=>void):()=>void;
 resources:{query():Promise<ResourceView>;subscribe(fn:(view:ResourceView)=>void):()=>void};
}
declare global { interface Window { portrait:PageBridge; } }
export function usePortraitResources(){
 const [context,setContext]=useState<PageContext>(()=>window.portrait.context);
 const [view,setView]=useState<ResourceView|null>(null);const [error,setError]=useState("");
 useEffect(()=>{let active=true;const bridge=window.portrait;const uncontext=bridge.onContext(setContext);const unsubscribe=bridge.resources.subscribe(value=>{if(active){setView(value);setError("");}});void bridge.ready.then(()=>bridge.resources.query()).then(value=>{if(active)setView(value);}).catch(error=>{if(active)setError(String(error));});return()=>{active=false;uncontext();unsubscribe();};},[]);
 return {context,view,error};
}
