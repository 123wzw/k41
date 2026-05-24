import React, { useEffect, useRef, useState, useCallback } from 'react';
import { Network } from 'vis-network/standalone';
import { DataSet } from 'vis-data/standalone';
import axios from 'axios';

const SERVICE_COLORS = [
  '#00d4ff', '#00ff88', '#ff6b6b', '#ffd93d', '#6c5ce7',
  '#fd79a8', '#00b894', '#e17055', '#74b9ff', '#55efc4'
];

const MOCK_SERVICES = [
  { id: 'api-gateway', name: 'API Gateway', calls: 15420 },
  { id: 'auth-service', name: 'Auth Service', calls: 8930 },
  { id: 'user-service', name: 'User Service', calls: 12450 },
  { id: 'order-service', name: 'Order Service', calls: 7620 },
  { id: 'payment-service', name: 'Payment Service', calls: 5840 },
  { id: 'inventory-service', name: 'Inventory Service', calls: 6210 },
  { id: 'notification-service', name: 'Notification Service', calls: 3890 },
  { id: 'analytics-service', name: 'Analytics Service', calls: 4120 },
];

const MOCK_EDGES = [
  { from: 'api-gateway', to: 'auth-service', calls: 8930, avgLatency: 23 },
  { from: 'api-gateway', to: 'user-service', calls: 12450, avgLatency: 45 },
  { from: 'api-gateway', to: 'order-service', calls: 7620, avgLatency: 67 },
  { from: 'user-service', to: 'auth-service', calls: 3200, avgLatency: 15 },
  { from: 'order-service', to: 'payment-service', calls: 5840, avgLatency: 120 },
  { from: 'order-service', to: 'inventory-service', calls: 6210, avgLatency: 89 },
  { from: 'order-service', to: 'notification-service', calls: 2890, avgLatency: 45 },
  { from: 'payment-service', to: 'notification-service', calls: 1560, avgLatency: 34 },
  { from: 'user-service', to: 'analytics-service', calls: 4120, avgLatency: 56 },
  { from: 'order-service', to: 'analytics-service', calls: 3200, avgLatency: 28 },
];

const MOCK_ALERTS = [
  { id: '1', service: 'order-service', level: 'critical', message: 'P99 latency 612ms exceeds threshold 500ms', p99: 612, threshold: 500 },
  { id: '2', service: 'payment-service', level: 'warning', message: 'P99 latency 345ms exceeds threshold 300ms', p99: 345, threshold: 300 },
];

function App() {
  const networkRef = useRef(null);
  const containerRef = useRef(null);
  const [selectedService, setSelectedService] = useState(null);
  const [edgeInfo, setEdgeInfo] = useState(null);
  const [alerts, setAlerts] = useState(MOCK_ALERTS);
  const [anomalousEdges, setAnomalousEdges] = useState({});
  const [stats, setStats] = useState({
    totalServices: 8,
    totalEdges: 10,
    totalTraces: 12847,
    avgLatency: 68,
    errorRate: 0.8,
    requestsPerSec: 2456,
    activeAlerts: 2,
  });
  const [services, setServices] = useState(MOCK_SERVICES);
  const [useMockData, setUseMockData] = useState(true);

  const fetchAlerts = useCallback(async () => {
    try {
      const response = await axios.get('http://localhost:9090/api/v1/alerts', { timeout: 3000 });
      if (response.data && response.data.alerts) {
        setAlerts(response.data.alerts);
        setStats(prev => ({ ...prev, activeAlerts: response.data.count }));
        setUseMockData(false);

        const anomalies = {};
        response.data.alerts.forEach(alert => {
          anomalies[alert.service] = alert.level;
        });
        setAnomalousEdges(anomalies);
      }
    } catch (err) {
      setUseMockData(true);
      const anomalies = {};
      MOCK_ALERTS.forEach(alert => {
        anomalies[alert.service] = alert.level;
      });
      setAnomalousEdges(anomalies);
    }
  }, []);

  const initNetwork = useCallback(() => {
    if (!containerRef.current) return;

    const nodeData = services.map((s, i) => {
      const hasAlert = anomalousEdges[s.id];
      const nodeColor = hasAlert === 'critical' ? '#ff0000' :
                        hasAlert === 'warning' ? '#ffa500' :
                        SERVICE_COLORS[i % SERVICE_COLORS.length];

      return {
        id: s.id,
        label: s.name,
        color: {
          background: nodeColor,
          border: nodeColor,
          highlight: {
            background: nodeColor,
            border: '#ffffff',
          },
        },
        font: { color: '#ffffff', size: 14 },
        shape: 'box',
        borderWidth: hasAlert ? 4 : 2,
        borderWidthSelected: 3,
        shadow: true,
        size: 25,
        title: hasAlert ? `⚠️ ${hasAlert.toUpperCase()}: High latency detected` : '',
      };
    });

    const nodes = new DataSet(nodeData);

    const edgeData = MOCK_EDGES.map((e, i) => {
      const edgeKey = e.from;
      const hasAlert = anomalousEdges[edgeKey];
      const edgeColor = hasAlert === 'critical' ? '#ff0000' :
                        hasAlert === 'warning' ? '#ffa500' :
                        '#00d4ff';

      return {
        id: `edge-${i}`,
        from: e.from,
        to: e.to,
        width: hasAlert ? Math.min(Math.max(e.calls / 500, 4), 15) : Math.min(Math.max(e.calls / 1000, 2), 10),
        color: {
          color: edgeColor,
          highlight: hasAlert ? '#ff4444' : '#00ff88',
          hover: hasAlert ? '#ff6666' : '#00b8e6',
        },
        arrows: {
          to: { enabled: true, scaleFactor: hasAlert ? 1.2 : 0.8 },
        },
        smooth: {
          type: 'curvedCW',
          roundness: 0.2,
        },
        shadow: hasAlert,
        data: e,
      };
    });

    const edges = new DataSet(edgeData);

    const options = {
      nodes: {
        shape: 'dot',
        size: 30,
        font: {
          size: 14,
          color: '#ffffff',
          strokeWidth: 0,
        },
      },
      edges: {
        width: 2,
        color: {
          color: '#00d4ff',
          highlight: '#00ff88',
          hover: '#00b8e6',
        },
        smooth: {
          type: 'dynamic',
        },
      },
      physics: {
        enabled: true,
        barnesHut: {
          gravitationalConstant: -3000,
          centralGravity: 0.3,
          springLength: 150,
          springConstant: 0.04,
          damping: 0.09,
          avoidOverlap: 0.5,
        },
        stabilization: {
          enabled: true,
          iterations: 1000,
          updateInterval: 25,
        },
      },
      interaction: {
        hover: true,
        tooltipDelay: 200,
        hideEdgesOnDrag: false,
        hideNodesOnDrag: false,
      },
    };

    const network = new Network(containerRef.current, { nodes, edges }, options);

    network.on('selectNode', (params) => {
      if (params.nodes.length > 0) {
        setSelectedService(params.nodes[0]);
        setEdgeInfo(null);
      }
    });

    network.on('selectEdge', (params) => {
      if (params.edges.length > 0) {
        const edgeId = params.edges[0];
        const edge = edges.get(edgeId);
        if (edge && edge.data) {
          setEdgeInfo({
            ...edge.data,
            fromName: services.find(s => s.id === edge.data.from)?.name,
            toName: services.find(s => s.id === edge.data.to)?.name,
            x: params.event?.center?.x || 100,
            y: params.event?.center?.y || 100,
          });
        }
        setSelectedService(null);
      }
    });

    network.on('click', (params) => {
      if (params.nodes.length === 0 && params.edges.length === 0) {
        setSelectedService(null);
        setEdgeInfo(null);
      }
    });

    networkRef.current = network;
  }, [services, anomalousEdges]);

  useEffect(() => {
    initNetwork();
    return () => {
      if (networkRef.current) {
        networkRef.current.destroy();
      }
    };
  }, [initNetwork]);

  useEffect(() => {
    fetchAlerts();
    const interval = setInterval(fetchAlerts, 5000);
    return () => clearInterval(interval);
  }, [fetchAlerts]);

  useEffect(() => {
    const interval = setInterval(() => {
      setStats(prev => ({
        ...prev,
        totalTraces: prev.totalTraces + Math.floor(Math.random() * 100),
        requestsPerSec: Math.floor(2000 + Math.random() * 1000),
        avgLatency: Math.floor(60 + Math.random() * 20),
      }));
    }, 2000);
    return () => clearInterval(interval);
  }, []);

  const refreshData = () => {
    fetchAlerts();
    if (networkRef.current) {
      networkRef.current.fit();
    }
  };

  const getServiceColor = (index, serviceId) => {
    const hasAlert = anomalousEdges[serviceId];
    if (hasAlert === 'critical') return '#ff0000';
    if (hasAlert === 'warning') return '#ffa500';
    return SERVICE_COLORS[index % SERVICE_COLORS.length];
  };

  const getAlertIcon = (level) => {
    if (level === 'critical') return '🔴';
    if (level === 'warning') return '🟠';
    return '🟢';
  };

  return (
    <div className="App">
      <header className="header">
        <h1>🔍 eBPF Microservice Tracing</h1>
        <div className="status" style={{ gap: '20px' }}>
          {stats.activeAlerts > 0 && (
            <div className="alert-badge">
              <span className="alert-icon">🚨</span>
              <span className="alert-count">{stats.activeAlerts}</span>
            </div>
          )}
          <div className="status">
            <span className="status-dot"></span>
            <span>{useMockData ? 'Demo Mode' : 'Connected'}</span>
          </div>
        </div>
      </header>

      <div className="main-content">
        <div className="topology-panel">
          <div className="panel-header">
            <h2>Service Dependency Topology</h2>
            <div className="legend">
              <div className="legend-item">
                <span className="legend-dot" style={{ backgroundColor: '#00d4ff' }}></span>
                <span>Normal</span>
              </div>
              <div className="legend-item">
                <span className="legend-dot" style={{ backgroundColor: '#ffa500' }}></span>
                <span>Warning</span>
              </div>
              <div className="legend-item">
                <span className="legend-dot" style={{ backgroundColor: '#ff0000' }}></span>
                <span>Critical</span>
              </div>
            </div>
            <div className="controls">
              <button className="btn btn-secondary" onClick={refreshData}>
                🔄 Refresh
              </button>
              <button className="btn btn-primary" onClick={() => window.open('http://localhost:16686', '_blank')}>
                📊 Jaeger UI
              </button>
            </div>
          </div>
          <div ref={containerRef} className="network-container" style={{ position: 'relative' }}>
            {edgeInfo && (
              <div className="edge-info" style={{ left: edgeInfo.x + 10, top: edgeInfo.y + 10 }}>
                <span className="close-btn" onClick={() => setEdgeInfo(null)}>×</span>
                <h4>Connection Details</h4>
                <p><strong>From:</strong> {edgeInfo.fromName}</p>
                <p><strong>To:</strong> {edgeInfo.toName}</p>
                <p><strong>Total Calls:</strong> {edgeInfo.calls.toLocaleString()}</p>
                <p><strong>Avg Latency:</strong> {edgeInfo.avgLatency}ms</p>
                <p><strong>Error Rate:</strong> {(edgeInfo.calls * 0.005).toFixed(2)}%</p>
              </div>
            )}
          </div>
        </div>

        <div className="sidebar">
          <div className="stats-panel">
            <h2>📈 Real-time Stats</h2>
            <div className="stats-grid">
              <div className="stat-card">
                <div className="value">{stats.totalServices}</div>
                <div className="label">Services</div>
              </div>
              <div className="stat-card">
                <div className="value">{stats.totalTraces.toLocaleString()}</div>
                <div className="label">Total Traces</div>
              </div>
              <div className="stat-card">
                <div className="value">{stats.requestsPerSec}/s</div>
                <div className="label">Requests/s</div>
              </div>
              <div className="stat-card">
                <div className="value">{stats.avgLatency}ms</div>
                <div className="label">Avg Latency</div>
              </div>
              <div className="stat-card">
                <div className="value" style={{ color: '#00ff88' }}>{stats.errorRate}%</div>
                <div className="label">Error Rate</div>
              </div>
              <div className="stat-card alert-stat">
                <div className="value" style={{ color: stats.activeAlerts > 0 ? '#ff6b6b' : '#00ff88' }}>
                  {stats.activeAlerts}
                </div>
                <div className="label">Active Alerts</div>
              </div>
            </div>
          </div>

          <div className="alerts-panel">
            <h2>🚨 Active Alerts</h2>
            {alerts.length === 0 ? (
              <div className="no-alerts">
                <span className="no-alerts-icon">✅</span>
                <span>No active alerts</span>
              </div>
            ) : (
              <div className="alert-list">
                {alerts.map((alert) => (
                  <div key={alert.id} className={`alert-item ${alert.level}`}>
                    <div className="alert-header">
                      <span className="alert-level">{getAlertIcon(alert.level)} {alert.level.toUpperCase()}</span>
                      <span className="alert-service">{alert.service}</span>
                    </div>
                    <div className="alert-message">{alert.message}</div>
                    <div className="alert-metrics">
                      <span>P99: {alert.p99?.toFixed?.(0) || alert.value?.toFixed?.(0) || 'N/A'}ms</span>
                      <span>Threshold: {alert.threshold || alert.p99ThresholdMs || 500}ms</span>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>

          <div className="services-panel">
            <h2>🎯 Services</h2>
            <div className="service-list">
              {services.map((service, index) => (
                <div
                  key={service.id}
                  className={`service-item ${selectedService === service.id ? 'selected' : ''} ${anomalousEdges[service.id] ? 'has-alert' : ''}`}
                  onClick={() => setSelectedService(service.id)}
                >
                  <div
                    className="service-dot"
                    style={{ backgroundColor: getServiceColor(index, service.id) }}
                  ></div>
                  <div className="service-info">
                    <div className="service-name">
                      {service.name}
                      {anomalousEdges[service.id] && (
                        <span className="service-alert">{getAlertIcon(anomalousEdges[service.id])}</span>
                      )}
                    </div>
                    <div className="service-calls">{service.calls.toLocaleString()} calls</div>
                  </div>
                </div>
              ))}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

export default App;
